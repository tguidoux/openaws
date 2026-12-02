package s3

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

var bucketNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

// ValidateBucketName checks the S3 bucket naming rules.
func ValidateBucketName(name string) error {
	invalid := func() error {
		e := newErr(CodeInvalidBucketName, http.StatusBadRequest, "The specified bucket is not valid.")
		e.Resource = name
		return e
	}
	if !bucketNameRe.MatchString(name) || strings.Contains(name, "..") ||
		strings.Contains(name, ".-") || strings.Contains(name, "-.") || net.ParseIP(name) != nil ||
		strings.HasPrefix(name, "xn--") || strings.HasSuffix(name, "-s3alias") {
		return invalid()
	}
	return nil
}

// CreateBucket creates a bucket. location is the requested
// LocationConstraint ("" = us-east-1); it must match the engine region.
func (e *Engine) CreateBucket(ctx context.Context, name, location string) (*Bucket, error) {
	return e.CreateBucketWithTags(ctx, name, location, nil)
}

// CreateBucketWithTags creates a bucket with initial tags
// (CreateBucketConfiguration.Tags), validated like PutBucketTagging.
func (e *Engine) CreateBucketWithTags(ctx context.Context, name, location string, tags map[string]string) (*Bucket, error) {
	if err := ValidateBucketName(name); err != nil {
		return nil, err
	}
	if err := ValidateTags(tags, 50); err != nil {
		return nil, err
	}
	if location != "" && location != e.opts.Region && !(location == "US" && e.opts.Region == "us-east-1") {
		return nil, newErr("IllegalLocationConstraintException", http.StatusBadRequest,
			"The %s location constraint is incompatible for the region specific endpoint this request was sent to.", location)
	}
	b := &Bucket{Name: name, CreationDate: e.now(), Region: e.opts.Region}
	if len(tags) > 0 {
		b.Tags = tags
	}
	err := e.store.Update(func(tx kv.Tx) error {
		if _, err := tx.Get(bucketBuckets, name); err == nil {
			e := newErr(CodeBucketAlreadyOwnedByYou, http.StatusConflict,
				"Your previous request to create the named bucket succeeded and you already own it.")
			e.Resource = name
			return e
		} else if !errors.Is(err, kv.ErrNotFound) {
			return err
		}
		return kv.PutJSON(tx, bucketBuckets, name, b)
	})
	if err != nil {
		return nil, err
	}
	return b, nil
}

// GetBucket returns a bucket.
func (e *Engine) GetBucket(ctx context.Context, name string) (*Bucket, error) {
	var b Bucket
	err := e.store.View(func(r kv.Reader) error { return getBucket(r, name, &b) })
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func getBucket(r kv.Reader, name string, b *Bucket) error {
	if err := kv.GetJSON(r, bucketBuckets, name, b); err != nil {
		if errors.Is(err, kv.ErrNotFound) {
			return errNoSuchBucket(name)
		}
		return err
	}
	return nil
}

// ListBuckets returns every bucket sorted by name, optionally filtered by
// prefix.
func (e *Engine) ListBuckets(ctx context.Context, prefix string) ([]Bucket, error) {
	var out []Bucket
	err := e.store.View(func(r kv.Reader) error {
		var err error
		out, err = kv.ListJSON[Bucket](r, bucketBuckets, prefix)
		return err
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, err
}

// DeleteBucket deletes an empty bucket (no versions, delete markers or
// in-progress uploads).
func (e *Engine) DeleteBucket(ctx context.Context, name string) error {
	return e.store.Update(func(tx kv.Tx) error {
		var b Bucket
		if err := getBucket(tx, name, &b); err != nil {
			return err
		}
		for _, kvb := range []string{bucketVersions, bucketUploads} {
			entries, err := tx.List(kvb, name+sep)
			if err != nil {
				return err
			}
			if len(entries) > 0 {
				e := newErr(CodeBucketNotEmpty, http.StatusConflict, "The bucket you tried to delete is not empty")
				e.Resource = name
				return e
			}
		}
		return tx.Delete(bucketBuckets, name)
	})
}

// updateBucket applies fn to a bucket in one transaction.
func (e *Engine) updateBucket(name string, fn func(b *Bucket) error) error {
	return e.store.Update(func(tx kv.Tx) error {
		var b Bucket
		if err := getBucket(tx, name, &b); err != nil {
			return err
		}
		if err := fn(&b); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketBuckets, name, &b)
	})
}

// PutBucketVersioning sets the versioning state (Enabled or Suspended).
// Like AWS, a bucket can never go back to the unversioned state.
func (e *Engine) PutBucketVersioning(ctx context.Context, name, status string) error {
	if status != VersioningEnabled && status != VersioningSuspended {
		return newErr(CodeIllegalVersioningConfig, http.StatusBadRequest,
			"The versioning configuration specified in the request is invalid.")
	}
	return e.updateBucket(name, func(b *Bucket) error { b.Versioning = status; return nil })
}

// PutBucketTagging replaces the bucket tags.
func (e *Engine) PutBucketTagging(ctx context.Context, name string, tags map[string]string) error {
	if err := ValidateTags(tags, 50); err != nil {
		return err
	}
	return e.updateBucket(name, func(b *Bucket) error { b.Tags = tags; return nil })
}

// TagBucket adds or updates bucket tags, keeping the other tags (S3 Control
// TagResource). The bucket tags are the same as PutBucketTagging's.
func (e *Engine) TagBucket(ctx context.Context, name string, tags map[string]string) error {
	return e.updateBucket(name, func(b *Bucket) error {
		merged := make(map[string]string, len(b.Tags)+len(tags))
		for k, v := range b.Tags {
			merged[k] = v
		}
		for k, v := range tags {
			merged[k] = v
		}
		if err := ValidateTags(merged, 50); err != nil {
			return err
		}
		b.Tags = merged
		return nil
	})
}

// UntagBucket removes bucket tags by key (S3 Control UntagResource).
// Missing keys are ignored.
func (e *Engine) UntagBucket(ctx context.Context, name string, keys []string) error {
	return e.updateBucket(name, func(b *Bucket) error {
		for _, k := range keys {
			delete(b.Tags, k)
		}
		if len(b.Tags) == 0 {
			b.Tags = nil
		}
		return nil
	})
}

// DeleteBucketTagging removes the bucket tags.
func (e *Engine) DeleteBucketTagging(ctx context.Context, name string) error {
	return e.updateBucket(name, func(b *Bucket) error { b.Tags = nil; return nil })
}

// PutBucketPolicy stores a bucket policy after validating it.
func (e *Engine) PutBucketPolicy(ctx context.Context, name, policy string) error {
	if _, err := iampolicy.Parse(policy, iampolicy.ResourcePolicy); err != nil {
		return newErr(CodeMalformedPolicy, http.StatusBadRequest, "Policy has invalid resource: %v", err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(policy)); err == nil {
		policy = compact.String()
	}
	return e.updateBucket(name, func(b *Bucket) error { b.Policy = policy; return nil })
}

// DeleteBucketPolicy removes the bucket policy.
func (e *Engine) DeleteBucketPolicy(ctx context.Context, name string) error {
	return e.updateBucket(name, func(b *Bucket) error { b.Policy = ""; return nil })
}

// PutBucketCORS replaces the CORS configuration.
func (e *Engine) PutBucketCORS(ctx context.Context, name string, rules []CORSRule) error {
	if len(rules) == 0 || len(rules) > 100 {
		return newErr(CodeMalformedXML, http.StatusBadRequest, "The CORS configuration must have between 1 and 100 rules.")
	}
	for _, r := range rules {
		if len(r.AllowedMethods) == 0 || len(r.AllowedOrigins) == 0 {
			return newErr(CodeMalformedXML, http.StatusBadRequest, "Every CORS rule needs AllowedMethod and AllowedOrigin.")
		}
		for _, m := range r.AllowedMethods {
			switch m {
			case "GET", "PUT", "POST", "DELETE", "HEAD":
			default:
				return errInvalidArgument("Found unsupported HTTP method in CORS config. Unsupported method is %s", m)
			}
		}
	}
	return e.updateBucket(name, func(b *Bucket) error { b.CORS = rules; return nil })
}

// DeleteBucketCORS removes the CORS configuration.
func (e *Engine) DeleteBucketCORS(ctx context.Context, name string) error {
	return e.updateBucket(name, func(b *Bucket) error { b.CORS = nil; return nil })
}

// MatchCORS returns the first CORS rule of the bucket allowing origin,
// method and every requested header, or nil.
func MatchCORS(rules []CORSRule, origin, method string, headers []string) *CORSRule {
	for i := range rules {
		r := &rules[i]
		if !anyWildcard(r.AllowedOrigins, origin, false) || !containsFold(r.AllowedMethods, method) {
			continue
		}
		ok := true
		for _, h := range headers {
			if h = strings.TrimSpace(h); h != "" && !anyWildcard(r.AllowedHeaders, h, true) {
				ok = false
				break
			}
		}
		if ok {
			return r
		}
	}
	return nil
}

func anyWildcard(patterns []string, v string, fold bool) bool {
	for _, p := range patterns {
		if fold {
			p, v = strings.ToLower(p), strings.ToLower(v)
		}
		if p == "*" || p == v {
			return true
		}
		if before, after, ok := strings.Cut(p, "*"); ok && strings.HasPrefix(v, before) && strings.HasSuffix(v, after) && len(v) >= len(before)+len(after) {
			return true
		}
	}
	return false
}

func containsFold(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(s, v) {
			return true
		}
	}
	return false
}

// ValidateTags checks the S3 tag limits (keys 1-128, values 0-256 chars).
func ValidateTags(tags map[string]string, max int) error {
	if len(tags) > max {
		return newErr(CodeInvalidTag, http.StatusBadRequest, "Object tags cannot be greater than %d", max)
	}
	for k, v := range tags {
		if k == "" || len(k) > 128 {
			return newErr(CodeInvalidTag, http.StatusBadRequest, "The TagKey you have provided is invalid")
		}
		if len(v) > 256 {
			return newErr(CodeInvalidTag, http.StatusBadRequest, "The TagValue you have provided is invalid")
		}
		if strings.HasPrefix(strings.ToLower(k), "aws:") {
			return newErr(CodeInvalidTag, http.StatusBadRequest, "Your TagKey cannot be prefixed with aws:")
		}
	}
	return nil
}
