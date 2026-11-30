package s3

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

const (
	// MinPartSize is the smallest allowed part, except the last (5 MiB).
	MinPartSize = 5 << 20
	// MaxPartNumber is the highest part number.
	MaxPartNumber = 10000
)

func uploadKey(bucket, key, uploadID string) string { return bucket + sep + key + sep + uploadID }

func partKey(uploadID string, n int) string { return fmt.Sprintf("%s%s%05d", uploadID, sep, n) }

func errNoSuchUpload(uploadID string) *Error {
	e := newErr(CodeNoSuchUpload, http.StatusNotFound,
		"The specified upload does not exist. The upload ID may be invalid, or the upload may have been aborted or completed.")
	e.Resource = uploadID
	return e
}

func readUpload(r kv.Reader, bucket, key, uploadID string) (*Upload, error) {
	var b Bucket
	if err := getBucket(r, bucket, &b); err != nil {
		return nil, err
	}
	var u Upload
	if err := kv.GetJSON(r, bucketUploads, uploadKey(bucket, key, uploadID), &u); err != nil {
		if errors.Is(err, kv.ErrNotFound) {
			return nil, errNoSuchUpload(uploadID)
		}
		return nil, err
	}
	return &u, nil
}

// CreateMultipartUploadInput is a CreateMultipartUpload request.
type CreateMultipartUploadInput struct {
	Bucket            string
	Key               string
	Meta              ObjectMeta
	Tags              map[string]string
	ChecksumAlgorithm string
	ChecksumType      string
}

// CreateMultipartUpload starts a multipart upload.
func (e *Engine) CreateMultipartUpload(ctx context.Context, in *CreateMultipartUploadInput) (*Upload, error) {
	if err := ValidateKey(in.Key); err != nil {
		return nil, err
	}
	if err := ValidateTags(in.Tags, 10); err != nil {
		return nil, err
	}
	ckType := in.ChecksumType
	if in.ChecksumAlgorithm != "" && ckType == "" {
		ckType = ChecksumTypeComposite
		if in.ChecksumAlgorithm == ChecksumCRC64NVME {
			ckType = ChecksumTypeFullObject
		}
	}
	switch {
	case ckType != "" && in.ChecksumAlgorithm == "":
		return nil, errInvalidArgument("The x-amz-checksum-type header can only be used with the x-amz-checksum-algorithm header.")
	case ckType != "" && ckType != ChecksumTypeComposite && ckType != ChecksumTypeFullObject:
		return nil, errInvalidArgument("Value for x-amz-checksum-type header is invalid.")
	case ckType == ChecksumTypeFullObject && (in.ChecksumAlgorithm == ChecksumSHA1 || in.ChecksumAlgorithm == ChecksumSHA256):
		return nil, errInvalidArgument("The FULL_OBJECT checksum type cannot be used with the %s checksum algorithm.", in.ChecksumAlgorithm)
	case ckType == ChecksumTypeComposite && in.ChecksumAlgorithm == ChecksumCRC64NVME:
		return nil, errInvalidArgument("The COMPOSITE checksum type cannot be used with the CRC64NVME checksum algorithm.")
	}
	u := &Upload{
		Bucket: in.Bucket, Key: in.Key, UploadID: newVersionID() + newVersionID(), Initiated: e.now(),
		Meta: in.Meta, Tags: in.Tags, ChecksumAlgorithm: in.ChecksumAlgorithm, ChecksumType: ckType,
	}
	err := e.store.Update(func(tx kv.Tx) error {
		var b Bucket
		if err := getBucket(tx, in.Bucket, &b); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketUploads, uploadKey(u.Bucket, u.Key, u.UploadID), u)
	})
	if err != nil {
		return nil, err
	}
	return u, nil
}

// UploadPartInput is an UploadPart request.
type UploadPartInput struct {
	Bucket, Key, UploadID string
	PartNumber            int
	Body                  io.Reader
	ContentMD5            string
	Checksum              *ChecksumInput
}

// UploadPart stores one part of a multipart upload (replacing a part with
// the same number).
func (e *Engine) UploadPart(ctx context.Context, in *UploadPartInput) (*Part, error) {
	if in.PartNumber < 1 || in.PartNumber > MaxPartNumber {
		return nil, errInvalidArgument("Part number must be an integer between 1 and 10000, inclusive")
	}
	var u *Upload
	if err := e.store.View(func(r kv.Reader) error {
		var err error
		u, err = readUpload(r, in.Bucket, in.Key, in.UploadID)
		return err
	}); err != nil {
		return nil, err
	}
	ck := in.Checksum
	if ck == nil && u.ChecksumAlgorithm != "" {
		ck = &ChecksumInput{Algorithm: u.ChecksumAlgorithm}
	}
	if ck != nil && u.ChecksumAlgorithm != "" && ck.Algorithm != u.ChecksumAlgorithm {
		return nil, errInvalidArgument("Checksum Type mismatch occurred, expected checksum Type: %s, actual checksum Type: %s",
			lower(u.ChecksumAlgorithm), lower(ck.Algorithm))
	}
	stored, err := e.storeBody(in.Body, ck, in.ContentMD5)
	if err != nil {
		return nil, err
	}
	p := &Part{
		PartNumber: in.PartNumber, ETag: stored.etag, Size: stored.size,
		DataID: stored.dataID, LastModified: e.now(), Checksum: stored.checksum,
	}
	return p, e.savePart(in.Bucket, in.Key, in.UploadID, p)
}

// savePart stores a part, replacing (and freeing) a previous part with the
// same number.
func (e *Engine) savePart(bucket, key, uploadID string, p *Part) error {
	var orphan string
	err := e.store.Update(func(tx kv.Tx) error {
		if _, err := readUpload(tx, bucket, key, uploadID); err != nil {
			return err
		}
		var old Part
		if err := kv.GetJSON(tx, bucketParts, partKey(uploadID, p.PartNumber), &old); err == nil {
			orphan = old.DataID
		}
		return kv.PutJSON(tx, bucketParts, partKey(uploadID, p.PartNumber), p)
	})
	if err != nil {
		_ = e.data.Delete(p.DataID)
		return err
	}
	if orphan != "" && orphan != p.DataID {
		_ = e.data.Delete(orphan)
	}
	return nil
}

// UploadPartCopy copies a range of an existing object into a part.
func (e *Engine) UploadPartCopy(ctx context.Context, bucket, key, uploadID string, partNumber int,
	srcBucket, srcKey, srcVersionID string, rng *ByteRange, cond Conditions) (*Part, *Object, error) {
	if partNumber < 1 || partNumber > MaxPartNumber {
		return nil, nil, errInvalidArgument("Part number must be an integer between 1 and 10000, inclusive")
	}
	var u *Upload
	if err := e.store.View(func(r kv.Reader) error {
		var err error
		u, err = readUpload(r, bucket, key, uploadID)
		return err
	}); err != nil {
		return nil, nil, err
	}
	src, err := e.HeadObject(ctx, srcBucket, srcKey, srcVersionID)
	if err != nil {
		return nil, nil, err
	}
	if err := cond.Check(src); err != nil {
		return nil, nil, errPrecondition()
	}
	body, err := e.OpenObject(src)
	if err != nil {
		return nil, nil, err
	}
	defer body.Close()
	var r io.Reader = body
	if rng != nil {
		start, length, err := rng.Resolve(src.Size)
		if err != nil {
			return nil, nil, errInvalidArgument("The x-amz-copy-source-range value must be of the form bytes=first-last where first and last are the zero-based offsets of the first and last bytes to copy")
		}
		if _, err := body.Seek(start, io.SeekStart); err != nil {
			return nil, nil, err
		}
		r = io.LimitReader(body, length)
	}
	var ck *ChecksumInput
	if u.ChecksumAlgorithm != "" {
		ck = &ChecksumInput{Algorithm: u.ChecksumAlgorithm}
	}
	stored, err := e.storeBody(r, ck, "")
	if err != nil {
		return nil, nil, err
	}
	p := &Part{PartNumber: partNumber, ETag: stored.etag, Size: stored.size, DataID: stored.dataID,
		LastModified: e.now(), Checksum: stored.checksum}
	return p, src, e.savePart(bucket, key, uploadID, p)
}

// CompletedPart is one part listed in CompleteMultipartUpload.
type CompletedPart struct {
	PartNumber int
	ETag       string
	// Checksum is the part checksum sent by the client ("" when absent).
	Checksum string
}

// CompleteMultipartUploadInput is a CompleteMultipartUpload request.
type CompleteMultipartUploadInput struct {
	Bucket, Key, UploadID string
	Parts                 []CompletedPart
	// ExpectedChecksum is the full-object or composite checksum sent by the
	// client ("" when absent).
	ExpectedChecksum string
	IfMatch          string
	IfNoneMatch      string
}

// CompleteMultipartUpload assembles the listed parts into the object.
func (e *Engine) CompleteMultipartUpload(ctx context.Context, in *CompleteMultipartUploadInput) (*Object, error) {
	if len(in.Parts) == 0 {
		return nil, newErr(CodeMalformedXML, http.StatusBadRequest,
			"The XML you provided was not well-formed or did not validate against our published schema")
	}
	var u *Upload
	stored := map[int]Part{}
	if err := e.store.View(func(r kv.Reader) error {
		var err error
		if u, err = readUpload(r, in.Bucket, in.Key, in.UploadID); err != nil {
			return err
		}
		parts, err := kv.ListJSON[Part](r, bucketParts, in.UploadID+sep)
		for _, p := range parts {
			stored[p.PartNumber] = p
		}
		return err
	}); err != nil {
		return nil, err
	}

	prev := 0
	for _, cp := range in.Parts {
		if cp.PartNumber <= prev {
			return nil, newErr(CodeInvalidPartOrder, http.StatusBadRequest,
				"The list of parts was not in ascending order. Parts must be ordered by part number.")
		}
		prev = cp.PartNumber
	}
	var chosen []Part
	for i, cp := range in.Parts {
		p, ok := stored[cp.PartNumber]
		if !ok || !ETagMatches(cp.ETag, p.ETag) {
			return nil, newErr(CodeInvalidPart, http.StatusBadRequest,
				"One or more of the specified parts could not be found. The part may not have been uploaded, or the specified entity tag may not match the part's entity tag.")
		}
		if cp.Checksum != "" && p.Checksum.Value != "" && cp.Checksum != p.Checksum.Value {
			return nil, newErr(CodeInvalidPart, http.StatusBadRequest,
				"One or more of the specified parts could not be found. The part may not have been uploaded, or the specified entity tag may not match the part's entity tag.")
		}
		if i < len(in.Parts)-1 && p.Size < MinPartSize {
			return nil, newErr(CodeEntityTooSmall, http.StatusBadRequest,
				"Your proposed upload is smaller than the minimum allowed object size.")
		}
		chosen = append(chosen, p)
	}

	if err := e.checkWritePreconditions(in.Bucket, in.Key, in.IfMatch, in.IfNoneMatch); err != nil {
		return nil, err
	}

	// Concatenate the parts into one body (the data store keeps bodies as
	// single blobs, so ranged and partNumber reads stay simple).
	readers := make([]io.Reader, 0, len(chosen))
	var closers []io.Closer
	defer func() {
		for _, c := range closers {
			c.Close()
		}
	}()
	etags := make([]string, 0, len(chosen))
	sums := make([]string, 0, len(chosen))
	sizes := make([]int64, 0, len(chosen))
	for _, p := range chosen {
		rc, err := e.data.Open(p.DataID)
		if err != nil {
			return nil, fmt.Errorf("opening part %d: %w", p.PartNumber, err)
		}
		closers = append(closers, rc)
		readers = append(readers, rc)
		etags = append(etags, p.ETag)
		sums = append(sums, p.Checksum.Value)
		sizes = append(sizes, p.Size)
	}
	fullAlgo := ""
	if u.ChecksumType == ChecksumTypeFullObject {
		fullAlgo = u.ChecksumAlgorithm
	}
	var ck *ChecksumInput
	if fullAlgo != "" {
		ck = &ChecksumInput{Algorithm: fullAlgo, Expected: func() string { return in.ExpectedChecksum }}
	}
	body, err := e.storeBody(io.MultiReader(readers...), ck, "")
	if err != nil {
		return nil, err
	}
	obj := &Object{
		Bucket: in.Bucket, Key: in.Key, LastModified: e.now(),
		ETag: multipartETag(etags), Size: body.size, DataID: body.dataID,
		Meta: u.Meta, Tags: u.Tags, PartsCount: len(chosen), PartSizes: sizes,
	}
	switch u.ChecksumType {
	case ChecksumTypeFullObject:
		obj.Checksum = body.checksum
	case ChecksumTypeComposite:
		v, err := compositeChecksum(u.ChecksumAlgorithm, sums)
		if err != nil {
			_ = e.data.Delete(body.dataID)
			return nil, err
		}
		if in.ExpectedChecksum != "" && in.ExpectedChecksum != v {
			_ = e.data.Delete(body.dataID)
			return nil, newErr(CodeBadDigest, http.StatusBadRequest, "The %s you specified did not match the calculated checksum.", lower(u.ChecksumAlgorithm))
		}
		obj.Checksum = Checksum{Algorithm: u.ChecksumAlgorithm, Value: v, Type: ChecksumTypeComposite}
	}

	var partData []string
	var orphans []string
	err = e.store.Update(func(tx kv.Tx) error {
		if _, err := readUpload(tx, in.Bucket, in.Key, in.UploadID); err != nil {
			return err
		}
		var b Bucket
		if err := getBucket(tx, in.Bucket, &b); err != nil {
			return err
		}
		if in.IfMatch != "" || in.IfNoneMatch != "" {
			cur, err := readCurrent(tx, in.Bucket, in.Key)
			if err != nil && !IsCode(err, CodeNoSuchKey) {
				return err
			}
			if err := writePreconditions(cur, in.IfMatch, in.IfNoneMatch); err != nil {
				return err
			}
		}
		var err error
		if orphans, err = e.addVersion(tx, &b, obj); err != nil {
			return err
		}
		if partData, err = deleteUpload(tx, in.Bucket, in.Key, in.UploadID); err != nil {
			return err
		}
		return kv.PutJSON(tx, bucketBuckets, b.Name, &b)
	})
	if err != nil {
		_ = e.data.Delete(body.dataID)
		return nil, err
	}
	e.deleteData(append(orphans, partData...))
	return obj, nil
}

// deleteUpload removes an upload and its parts; it returns their data IDs.
func deleteUpload(tx kv.Tx, bucket, key, uploadID string) ([]string, error) {
	parts, err := kv.ListJSON[Part](tx, bucketParts, uploadID+sep)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(parts))
	for _, p := range parts {
		ids = append(ids, p.DataID)
		if err := tx.Delete(bucketParts, partKey(uploadID, p.PartNumber)); err != nil {
			return nil, err
		}
	}
	return ids, tx.Delete(bucketUploads, uploadKey(bucket, key, uploadID))
}

// AbortMultipartUpload discards an upload and its parts.
func (e *Engine) AbortMultipartUpload(ctx context.Context, bucket, key, uploadID string) error {
	var ids []string
	err := e.store.Update(func(tx kv.Tx) error {
		if _, err := readUpload(tx, bucket, key, uploadID); err != nil {
			return err
		}
		var err error
		ids, err = deleteUpload(tx, bucket, key, uploadID)
		return err
	})
	if err == nil {
		e.deleteData(ids)
	}
	return err
}

// ExpireUploads aborts uploads initiated more than ttl ago. It returns the
// number of uploads removed.
func (e *Engine) ExpireUploads(ctx context.Context, ttl time.Duration) (int, error) {
	var stale []Upload
	if err := e.store.View(func(r kv.Reader) error {
		uploads, err := kv.ListJSON[Upload](r, bucketUploads, "")
		for _, u := range uploads {
			if e.now().Sub(u.Initiated) > ttl {
				stale = append(stale, u)
			}
		}
		return err
	}); err != nil {
		return 0, err
	}
	n := 0
	for _, u := range stale {
		if err := e.AbortMultipartUpload(ctx, u.Bucket, u.Key, u.UploadID); err == nil {
			n++
		}
	}
	return n, nil
}

func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
