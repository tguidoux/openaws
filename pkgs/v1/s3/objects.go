package s3

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// MaxKeyLength is the longest object key (bytes), like AWS.
const MaxKeyLength = 1024

// ValidateKey checks an object key.
func ValidateKey(key string) error {
	if key == "" {
		return errInvalidArgument("Object key must not be empty.")
	}
	if len(key) > MaxKeyLength {
		return newErr(CodeKeyTooLong, http.StatusBadRequest, "Your key is too long")
	}
	if !utf8.ValidString(key) || strings.ContainsRune(key, 0) {
		return errInvalidArgument("Object key must be valid UTF-8 without NUL characters.")
	}
	return nil
}

func objectKey(bucket, key string) string { return bucket + sep + key }

func versionPrefix(bucket, key string) string { return bucket + sep + key + sep }

// versionSortKey orders versions newest first inside a key.
func (e *Engine) versionSortKey(versionID string) string {
	return fmt.Sprintf("%016x", uint64(math.MaxInt64-e.now().UnixNano())) + versionID
}

func newVersionID() string { return id.NewHexID() }

func newDataID() string { return id.NewHexID() }

// PutObjectInput is a PutObject request.
type PutObjectInput struct {
	Bucket   string
	Key      string
	Body     io.Reader
	Meta     ObjectMeta
	Tags     map[string]string
	Checksum *ChecksumInput
	// ContentMD5 is the base64 Content-MD5 header ("" when absent).
	ContentMD5 string
	// IfNoneMatch "*" fails when the key exists (conditional writes).
	IfNoneMatch string
	// IfMatch fails unless the current ETag matches.
	IfMatch string
}

// PutObject stores an object body and its metadata as a new version.
func (e *Engine) PutObject(ctx context.Context, in *PutObjectInput) (*Object, error) {
	if err := ValidateKey(in.Key); err != nil {
		return nil, err
	}
	if err := ValidateTags(in.Tags, 10); err != nil {
		return nil, err
	}
	b, err := e.GetBucket(ctx, in.Bucket)
	if err != nil {
		return nil, err
	}
	if err := e.checkWritePreconditions(in.Bucket, in.Key, in.IfMatch, in.IfNoneMatch); err != nil {
		return nil, err
	}
	stored, err := e.storeBody(in.Body, in.Checksum, in.ContentMD5)
	if err != nil {
		return nil, err
	}
	obj := &Object{
		Bucket: in.Bucket, Key: in.Key, LastModified: e.now(),
		ETag: stored.etag, Size: stored.size, DataID: stored.dataID,
		Meta: in.Meta, Tags: in.Tags, Checksum: stored.checksum,
	}
	if err := e.putVersion(b, obj, in.IfMatch, in.IfNoneMatch); err != nil {
		_ = e.data.Delete(stored.dataID)
		return nil, err
	}
	return obj, nil
}

type storedBody struct {
	dataID   string
	etag     string
	size     int64
	checksum Checksum
}

// storeBody streams a body into the data store while computing its MD5 and
// optional checksum, then verifies Content-MD5 and the client checksum.
func (e *Engine) storeBody(body io.Reader, ck *ChecksumInput, contentMD5 string) (*storedBody, error) {
	algo := ""
	if ck != nil {
		algo = ck.Algorithm
	}
	h := newHashingReader(body, algo, e.opts.MaxObjectSize)
	dataID := newDataID()
	size, err := e.data.Put(dataID, h)
	if err != nil {
		_ = e.data.Delete(dataID)
		var se *Error
		if errors.As(err, &se) {
			return nil, se
		}
		return nil, fmt.Errorf("storing object data: %w", err)
	}
	fail := func(err error) (*storedBody, error) {
		_ = e.data.Delete(dataID)
		return nil, err
	}
	if contentMD5 != "" {
		want, err := decodeBase64MD5(contentMD5)
		if err != nil {
			return fail(newErr(CodeInvalidDigest, http.StatusBadRequest, "The Content-MD5 you specified was invalid."))
		}
		if want != h.etag() {
			return fail(newErr(CodeBadDigest, http.StatusBadRequest, "The Content-MD5 you specified did not match what we received."))
		}
	}
	sb := &storedBody{dataID: dataID, etag: h.etag(), size: size}
	if algo != "" {
		got := h.checksumValue()
		if ck.Expected != nil {
			if want := ck.Expected(); want != "" && want != got {
				return fail(newErr(CodeBadDigest, http.StatusBadRequest,
					"The %s you specified did not match the calculated checksum.", strings.ToLower(algo)))
			}
		}
		sb.checksum = Checksum{Algorithm: algo, Value: got, Type: ChecksumTypeFullObject}
	}
	return sb, nil
}

// checkWritePreconditions evaluates If-Match / If-None-Match on writes.
func (e *Engine) checkWritePreconditions(bucket, key, ifMatch, ifNoneMatch string) error {
	if ifMatch == "" && ifNoneMatch == "" {
		return nil
	}
	cur, err := e.currentObject(bucket, key)
	if err != nil && !IsCode(err, CodeNoSuchKey) {
		return err
	}
	return writePreconditions(cur, ifMatch, ifNoneMatch)
}

func writePreconditions(cur *Object, ifMatch, ifNoneMatch string) error {
	if ifNoneMatch == "*" && cur != nil {
		return newErr(CodePreconditionFailed, http.StatusPreconditionFailed, "At least one of the pre-conditions you specified did not hold")
	}
	if ifMatch != "" {
		if cur == nil {
			return errNoSuchKey("")
		}
		if !ETagMatches(ifMatch, cur.ETag) {
			return newErr(CodePreconditionFailed, http.StatusPreconditionFailed, "At least one of the pre-conditions you specified did not hold")
		}
	}
	return nil
}

// ETagMatches reports whether an If-Match / If-None-Match header value
// matches etag ("*" matches everything).
func ETagMatches(header, etag string) bool {
	for _, v := range strings.Split(header, ",") {
		v = strings.TrimSpace(v)
		v = strings.TrimPrefix(v, "W/")
		if v == "*" || strings.Trim(v, `"`) == etag {
			return true
		}
	}
	return false
}

// putVersion stores obj as the newest version of its key, following the
// bucket's versioning state, and re-evaluates write preconditions inside the
// transaction.
func (e *Engine) putVersion(b *Bucket, obj *Object, ifMatch, ifNoneMatch string) error {
	var orphans []string
	err := e.store.Update(func(tx kv.Tx) error {
		var bucket Bucket
		if err := getBucket(tx, b.Name, &bucket); err != nil {
			return err
		}
		if ifMatch != "" || ifNoneMatch != "" {
			cur, err := readCurrent(tx, obj.Bucket, obj.Key)
			if err != nil && !IsCode(err, CodeNoSuchKey) {
				return err
			}
			if err := writePreconditions(cur, ifMatch, ifNoneMatch); err != nil {
				return err
			}
		}
		var err error
		orphans, err = e.addVersion(tx, &bucket, obj)
		if err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketBuckets, bucket.Name, &bucket)
	})
	if err == nil {
		e.deleteData(orphans)
	}
	return err
}

// addVersion writes obj as the newest version of its key (assigning its
// version ID) and refreshes the current object and the bucket stats. It
// returns the data IDs no longer referenced.
func (e *Engine) addVersion(tx kv.Tx, b *Bucket, obj *Object) ([]string, error) {
	var orphans []string
	if b.Versioning == VersioningEnabled {
		obj.VersionID = newVersionID()
	} else {
		// Unversioned and suspended buckets replace the "null" version.
		obj.VersionID = NullVersionID
		old, err := removeVersion(tx, obj.Bucket, obj.Key, NullVersionID)
		if err != nil {
			return nil, err
		}
		if old != nil && old.DataID != "" {
			orphans = append(orphans, old.DataID)
		}
	}
	sortKey := e.versionSortKey(obj.VersionID)
	if err := kv.PutJSON(tx, bucketVersions, versionPrefix(obj.Bucket, obj.Key)+sortKey, obj); err != nil {
		return nil, err
	}
	if err := tx.Put(bucketVIndex, versionPrefix(obj.Bucket, obj.Key)+obj.VersionID, []byte(sortKey)); err != nil {
		return nil, err
	}
	return orphans, refreshCurrent(tx, b, obj.Bucket, obj.Key)
}

// removeVersion deletes one version of a key (without refreshing the
// current object). It returns the removed version, or nil when missing.
func removeVersion(tx kv.Tx, bucket, key, versionID string) (*Object, error) {
	idx := versionPrefix(bucket, key) + versionID
	sortKey, err := tx.Get(bucketVIndex, idx)
	if errors.Is(err, kv.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var old Object
	vkey := versionPrefix(bucket, key) + string(sortKey)
	if err := kv.GetJSON(tx, bucketVersions, vkey, &old); err != nil && !errors.Is(err, kv.ErrNotFound) {
		return nil, err
	}
	if err := tx.Delete(bucketVersions, vkey); err != nil {
		return nil, err
	}
	if err := tx.Delete(bucketVIndex, idx); err != nil {
		return nil, err
	}
	return &old, nil
}

// refreshCurrent recomputes the current object of a key from its newest
// version and adjusts the bucket stats.
func refreshCurrent(tx kv.Tx, b *Bucket, bucket, key string) error {
	var prev *Object
	var p Object
	if err := kv.GetJSON(tx, bucketObjects, objectKey(bucket, key), &p); err == nil {
		prev = &p
	} else if !errors.Is(err, kv.ErrNotFound) {
		return err
	}
	versions, err := tx.List(bucketVersions, versionPrefix(bucket, key))
	if err != nil {
		return err
	}
	var next *Object
	if len(versions) > 0 {
		var n Object
		if err := kv.GetJSON(tx, bucketVersions, versions[0].Key, &n); err != nil {
			return err
		}
		if !n.DeleteMarker {
			next = &n
		}
	}
	if prev != nil {
		b.ObjectCount--
		b.Size -= prev.Size
	}
	if next == nil {
		return tx.Delete(bucketObjects, objectKey(bucket, key))
	}
	b.ObjectCount++
	b.Size += next.Size
	return kv.PutJSON(tx, bucketObjects, objectKey(bucket, key), next)
}

func readCurrent(r kv.Reader, bucket, key string) (*Object, error) {
	var o Object
	if err := kv.GetJSON(r, bucketObjects, objectKey(bucket, key), &o); err != nil {
		if errors.Is(err, kv.ErrNotFound) {
			return nil, errNoSuchKey(key)
		}
		return nil, err
	}
	return &o, nil
}

func (e *Engine) currentObject(bucket, key string) (*Object, error) {
	var o *Object
	err := e.store.View(func(r kv.Reader) error {
		var err error
		o, err = readCurrent(r, bucket, key)
		return err
	})
	return o, err
}

// HeadObject returns the metadata of an object version ("" = current). A
// delete marker is returned with a NoSuchKey (current) or MethodNotAllowed
// (explicit version) error, so the server can set x-amz-delete-marker.
func (e *Engine) HeadObject(ctx context.Context, bucket, key, versionID string) (*Object, error) {
	var obj *Object
	err := e.store.View(func(r kv.Reader) error {
		var b Bucket
		if err := getBucket(r, bucket, &b); err != nil {
			return err
		}
		if versionID == "" {
			o, err := readCurrent(r, bucket, key)
			if err == nil {
				obj = o
				return nil
			}
			if !IsCode(err, CodeNoSuchKey) {
				return err
			}
			// Report a current delete marker to the caller.
			versions, lerr := r.List(bucketVersions, versionPrefix(bucket, key))
			if lerr == nil && len(versions) > 0 {
				var dm Object
				if kv.GetJSON(r, bucketVersions, versions[0].Key, &dm) == nil && dm.DeleteMarker {
					obj = &dm
				}
			}
			return err
		}
		o, err := readVersion(r, bucket, key, versionID)
		if err != nil {
			return err
		}
		obj = o
		if o.DeleteMarker {
			return newErr(CodeMethodNotAllowed, http.StatusMethodNotAllowed, "The specified method is not allowed against this resource.")
		}
		return nil
	})
	return obj, err
}

func readVersion(r kv.Reader, bucket, key, versionID string) (*Object, error) {
	sortKey, err := r.Get(bucketVIndex, versionPrefix(bucket, key)+versionID)
	if errors.Is(err, kv.ErrNotFound) {
		if versionID == NullVersionID {
			return nil, errNoSuchKey(key)
		}
		e := newErr(CodeNoSuchVersion, http.StatusNotFound, "The specified version does not exist.")
		e.Resource = key
		return nil, e
	}
	if err != nil {
		return nil, err
	}
	var o Object
	if err := kv.GetJSON(r, bucketVersions, versionPrefix(bucket, key)+string(sortKey), &o); err != nil {
		return nil, err
	}
	return &o, nil
}

// OpenObject returns a seekable reader over an object's body.
func (e *Engine) OpenObject(obj *Object) (io.ReadSeekCloser, error) {
	if obj.Size == 0 && obj.DataID == "" {
		return nopSeekCloser{bytes.NewReader(nil)}, nil
	}
	rc, err := e.data.Open(obj.DataID)
	if errors.Is(err, ErrDataNotFound) {
		return nil, errNoSuchKey(obj.Key)
	}
	return rc, err
}

// DeleteResult describes a deleted object or version.
type DeleteResult struct {
	Key          string
	VersionID    string
	DeleteMarker bool
	// DeleteMarkerVersionID is the version ID of the created or removed
	// delete marker.
	DeleteMarkerVersionID string
}

// DeleteObject deletes an object. Without a version ID, versioned buckets
// get a delete marker; with one, that version is permanently removed.
// Deleting a missing key succeeds, like AWS.
func (e *Engine) DeleteObject(ctx context.Context, bucket, key, versionID, ifMatch string) (*DeleteResult, error) {
	res := &DeleteResult{Key: key}
	var orphans []string
	err := e.store.Update(func(tx kv.Tx) error {
		var b Bucket
		if err := getBucket(tx, bucket, &b); err != nil {
			return err
		}
		if ifMatch != "" {
			cur, err := readCurrent(tx, bucket, key)
			if err != nil {
				return err
			}
			if !ETagMatches(ifMatch, cur.ETag) {
				return newErr(CodePreconditionFailed, http.StatusPreconditionFailed, "At least one of the pre-conditions you specified did not hold")
			}
		}
		if versionID != "" {
			old, err := removeVersion(tx, bucket, key, versionID)
			if err != nil {
				return err
			}
			res.VersionID = versionID
			if old != nil {
				if old.DeleteMarker {
					res.DeleteMarker = true
					res.DeleteMarkerVersionID = versionID
				}
				if old.DataID != "" {
					orphans = append(orphans, old.DataID)
				}
			}
		} else if b.Versioning == "" {
			old, err := removeVersion(tx, bucket, key, NullVersionID)
			if err != nil {
				return err
			}
			if old != nil && old.DataID != "" {
				orphans = append(orphans, old.DataID)
			}
		} else {
			marker := &Object{Bucket: bucket, Key: key, DeleteMarker: true, LastModified: e.now()}
			o, err := e.addVersion(tx, &b, marker)
			if err != nil {
				return err
			}
			orphans = append(orphans, o...)
			res.DeleteMarker = true
			res.DeleteMarkerVersionID = marker.VersionID
			res.VersionID = marker.VersionID
		}
		if err := refreshCurrent(tx, &b, bucket, key); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketBuckets, bucket, &b)
	})
	if err != nil {
		return nil, err
	}
	e.deleteData(orphans)
	return res, nil
}

// ObjectIdentifier names an object (and optionally a version) to delete.
type ObjectIdentifier struct {
	Key       string
	VersionID string
}

// DeleteError is the failure of one key in DeleteObjects.
type DeleteError struct {
	Key       string
	VersionID string
	Code      string
	Message   string
}

// DeleteObjects deletes up to 1000 objects.
func (e *Engine) DeleteObjects(ctx context.Context, bucket string, objects []ObjectIdentifier) ([]DeleteResult, []DeleteError, error) {
	if len(objects) == 0 || len(objects) > 1000 {
		return nil, nil, newErr(CodeMalformedXML, http.StatusBadRequest,
			"The XML you provided was not well-formed or did not validate against our published schema")
	}
	if _, err := e.GetBucket(ctx, bucket); err != nil {
		return nil, nil, err
	}
	var deleted []DeleteResult
	var failed []DeleteError
	for _, o := range objects {
		res, err := e.DeleteObject(ctx, bucket, o.Key, o.VersionID, "")
		if err != nil {
			se := AsError(err)
			failed = append(failed, DeleteError{Key: o.Key, VersionID: o.VersionID, Code: se.Code, Message: se.Message})
			continue
		}
		deleted = append(deleted, *res)
	}
	return deleted, failed, nil
}

// CopyObjectInput is a CopyObject request.
type CopyObjectInput struct {
	SrcBucket, SrcKey, SrcVersionID string
	Bucket, Key                     string
	// ReplaceMetadata uses Meta instead of the source metadata
	// (x-amz-metadata-directive: REPLACE).
	ReplaceMetadata bool
	Meta            ObjectMeta
	// ReplaceTags uses Tags instead of the source tags
	// (x-amz-tagging-directive: REPLACE).
	ReplaceTags bool
	Tags        map[string]string
	// ChecksumAlgorithm computes a new checksum on the copy.
	ChecksumAlgorithm string
	// Source preconditions (x-amz-copy-source-if-*).
	Conditions Conditions
}

// CopyObject copies an object version into a new object.
func (e *Engine) CopyObject(ctx context.Context, in *CopyObjectInput) (*Object, *Object, error) {
	if err := ValidateKey(in.Key); err != nil {
		return nil, nil, err
	}
	src, err := e.HeadObject(ctx, in.SrcBucket, in.SrcKey, in.SrcVersionID)
	if err != nil {
		if IsCode(err, CodeMethodNotAllowed) {
			return nil, nil, errInvalidArgument("The source of a copy request may not specifically refer to a delete marker by version id.")
		}
		return nil, nil, err
	}
	if err := in.Conditions.Check(src); err != nil {
		if se := AsError(err); se.Code == CodeNotModified {
			return nil, nil, newErr(CodePreconditionFailed, http.StatusPreconditionFailed, "At least one of the pre-conditions you specified did not hold")
		}
		return nil, nil, err
	}
	if in.SrcBucket == in.Bucket && in.SrcKey == in.Key && in.SrcVersionID == "" && !in.ReplaceMetadata && !in.ReplaceTags && in.ChecksumAlgorithm == "" {
		return nil, nil, newErr(CodeInvalidRequest, http.StatusBadRequest,
			"This copy request is illegal because it is trying to copy an object to itself without changing the object's metadata, storage class, website redirect location or encryption attributes.")
	}
	b, err := e.GetBucket(ctx, in.Bucket)
	if err != nil {
		return nil, nil, err
	}
	body, err := e.OpenObject(src)
	if err != nil {
		return nil, nil, err
	}
	defer body.Close()
	algo := in.ChecksumAlgorithm
	if algo == "" {
		algo = src.Checksum.Algorithm
	}
	var ck *ChecksumInput
	if algo != "" {
		ck = &ChecksumInput{Algorithm: algo}
	}
	stored, err := e.storeBody(body, ck, "")
	if err != nil {
		return nil, nil, err
	}
	obj := &Object{
		Bucket: in.Bucket, Key: in.Key, LastModified: e.now(),
		ETag: stored.etag, Size: stored.size, DataID: stored.dataID,
		Meta: src.Meta, Tags: src.Tags, Checksum: stored.checksum,
	}
	if src.PartsCount > 0 && algo == "" {
		// Copies keep the multipart ETag semantics of AWS only for
		// same-size parts; a single-part copy has a plain MD5 ETag.
		obj.ETag = stored.etag
	}
	if in.ReplaceMetadata {
		obj.Meta = in.Meta
	}
	if in.ReplaceTags {
		if err := ValidateTags(in.Tags, 10); err != nil {
			_ = e.data.Delete(stored.dataID)
			return nil, nil, err
		}
		obj.Tags = in.Tags
	}
	if err := e.putVersion(b, obj, "", ""); err != nil {
		_ = e.data.Delete(stored.dataID)
		return nil, nil, err
	}
	return obj, src, nil
}

// GetObjectTagging returns the tags of an object version.
func (e *Engine) GetObjectTagging(ctx context.Context, bucket, key, versionID string) (*Object, error) {
	obj, err := e.HeadObject(ctx, bucket, key, versionID)
	if err != nil {
		return nil, err
	}
	return obj, nil
}

// PutObjectTagging replaces the tags of an object version.
func (e *Engine) PutObjectTagging(ctx context.Context, bucket, key, versionID string, tags map[string]string) (*Object, error) {
	if err := ValidateTags(tags, 10); err != nil {
		return nil, err
	}
	return e.updateVersion(bucket, key, versionID, func(o *Object) { o.Tags = tags })
}

// updateVersion applies fn to one version of a key (and to the current
// object when it is that version).
func (e *Engine) updateVersion(bucket, key, versionID string, fn func(o *Object)) (*Object, error) {
	var out *Object
	err := e.store.Update(func(tx kv.Tx) error {
		var b Bucket
		if err := getBucket(tx, bucket, &b); err != nil {
			return err
		}
		if versionID == "" {
			cur, err := readCurrent(tx, bucket, key)
			if err != nil {
				return err
			}
			versionID = cur.VersionID
		}
		sortKey, err := tx.Get(bucketVIndex, versionPrefix(bucket, key)+versionID)
		if errors.Is(err, kv.ErrNotFound) {
			return newErr(CodeNoSuchVersion, http.StatusNotFound, "The specified version does not exist.")
		}
		if err != nil {
			return err
		}
		vkey := versionPrefix(bucket, key) + string(sortKey)
		var o Object
		if err := kv.GetJSON(tx, bucketVersions, vkey, &o); err != nil {
			return err
		}
		if o.DeleteMarker {
			return newErr(CodeMethodNotAllowed, http.StatusMethodNotAllowed, "The specified method is not allowed against this resource.")
		}
		fn(&o)
		if err := kv.PutJSON(tx, bucketVersions, vkey, &o); err != nil {
			return err
		}
		out = &o
		return refreshCurrent(tx, &b, bucket, key)
	})
	return out, err
}

// deleteData removes bodies that are no longer referenced.
func (e *Engine) deleteData(ids []string) {
	for _, id := range ids {
		_ = e.data.Delete(id)
	}
}
