// Package s3 holds the domain logic of OpenS3, an S3-compatible object store:
// buckets, objects, versioning, multipart uploads, tagging, bucket policies
// and CORS. Metadata lives in the shared transactional kv store
// (pkgs/v1/common/kv: memory, SQLite, Badger or Postgres); object bodies live
// in a DataStore (memory or filesystem). Wire-protocol concerns (REST-XML,
// SigV4, aws-chunked) stay in apps/go/s3/server.
package s3

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// kv buckets.
const (
	bucketBuckets  = "s3_buckets"  // <bucket> -> Bucket
	bucketObjects  = "s3_objects"  // <bucket>\x00<key> -> Object (current, non-deleted version)
	bucketVersions = "s3_versions" // <bucket>\x00<key>\x00<sortKey> -> Object (every version, newest first)
	bucketVIndex   = "s3_vindex"   // <bucket>\x00<key>\x00<versionId> -> sortKey
	bucketUploads  = "s3_uploads"  // <bucket>\x00<key>\x00<uploadId> -> Upload
	bucketParts    = "s3_parts"    // <uploadId>\x00<%05d partNumber> -> Part
)

const sep = "\x00"

// NullVersionID is the version ID of objects written while versioning is not
// enabled.
const NullVersionID = "null"

// Options configures an Engine.
type Options struct {
	// Region is the AWS region of every bucket (LocationConstraint).
	Region string
	// AccountID is the AWS account that owns every bucket.
	AccountID string
	// Data stores object bodies (default: in memory).
	Data DataStore
	// MaxObjectSize bounds a single PutObject / UploadPart body in bytes
	// (0 = 5 GiB, the AWS limit).
	MaxObjectSize int64
	// Now overrides the clock (tests).
	Now func() time.Time
}

// Engine is the OpenS3 domain engine.
type Engine struct {
	store kv.Store
	data  DataStore
	opts  Options
	owner Owner

	gcMu         sync.Mutex
	gcCandidates map[string]bool
}

// New creates an Engine on store.
func New(store kv.Store, opts Options) *Engine {
	if opts.Data == nil {
		opts.Data = NewMemoryData()
	}
	if opts.MaxObjectSize <= 0 {
		opts.MaxObjectSize = 5 << 30
	}
	if opts.Region == "" {
		opts.Region = "us-east-1"
	}
	sum := sha256.Sum256([]byte("openaws-s3-owner:" + opts.AccountID))
	return &Engine{
		store: store, data: opts.Data, opts: opts,
		owner: Owner{ID: hex.EncodeToString(sum[:]), DisplayName: "openaws"},
	}
}

// Region returns the region of the engine's buckets.
func (e *Engine) Region() string { return e.opts.Region }

// AccountID returns the account that owns the buckets.
func (e *Engine) AccountID() string { return e.opts.AccountID }

// Owner returns the canonical owner of every bucket and object.
func (e *Engine) Owner() Owner { return e.owner }

// BucketArn returns the ARN of a bucket (arn:aws:s3:::<bucket>).
func BucketArn(bucket string) string { return "arn:aws:s3:::" + bucket }

// ObjectArn returns the ARN of an object (arn:aws:s3:::<bucket>/<key>).
func ObjectArn(bucket, key string) string { return "arn:aws:s3:::" + bucket + "/" + key }

// ParseBucketArn returns the bucket of a general purpose bucket ARN, in
// either the classic form (arn:aws:s3:::<bucket>) or the regional S3 Control
// form (arn:aws:s3:<region>:<account>:bucket/<bucket>), in any partition.
// Object, access point, job and other S3 ARNs are rejected with
// InvalidRequest.
func ParseBucketArn(arn string) (string, error) {
	invalid := newErr(CodeInvalidRequest, http.StatusBadRequest,
		"The resource ARN %q is not a supported S3 bucket ARN.", arn)
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) != 6 || parts[0] != "arn" || parts[1] == "" || parts[2] != "s3" {
		return "", invalid
	}
	region, account, resource := parts[3], parts[4], parts[5]
	var bucket string
	switch {
	case region == "" && account == "":
		bucket = resource
	case region != "" && account != "":
		var ok bool
		if bucket, ok = strings.CutPrefix(resource, "bucket/"); !ok {
			return "", invalid
		}
	default:
		return "", invalid
	}
	if bucket == "" || strings.Contains(bucket, "/") {
		return "", invalid
	}
	return bucket, nil
}

func (e *Engine) now() time.Time {
	if e.opts.Now != nil {
		return e.opts.Now().UTC()
	}
	return time.Now().UTC()
}

// Close closes the data store (the kv store is owned by the caller).
func (e *Engine) Close() error { return e.data.Close() }
