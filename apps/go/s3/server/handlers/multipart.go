package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/s3"
)

func (h *Handler) createMultipartUpload(req *request) error {
	meta := objectMeta(req.r.Header)
	if err := validateMetaSize(meta); err != nil {
		return err
	}
	tags, err := parseTagging(req.r.Header.Get("x-amz-tagging"))
	if err != nil {
		return err
	}
	algo := ""
	if v := req.r.Header.Get("x-amz-checksum-algorithm"); v != "" {
		if algo = s3.NormalizeChecksumAlgorithm(v); algo == "" {
			return &s3.Error{Code: s3.CodeInvalidRequest, Status: http.StatusBadRequest, Message: "Checksum algorithm provided is unsupported."}
		}
	}
	u, err := h.engine.CreateMultipartUpload(ctxOf(req), &s3.CreateMultipartUploadInput{
		Bucket: req.bucket, Key: req.key, Meta: meta, Tags: tags,
		ChecksumAlgorithm: algo, ChecksumType: strings.ToUpper(req.r.Header.Get("x-amz-checksum-type")),
	})
	if err != nil {
		return err
	}
	if u.ChecksumAlgorithm != "" {
		req.w.Header().Set("x-amz-checksum-algorithm", u.ChecksumAlgorithm)
		req.w.Header().Set("x-amz-checksum-type", u.ChecksumType)
	}
	return writeXML(req.w, initiateMultipartUploadResult{Xmlns: XMLNamespace, Bucket: req.bucket, Key: req.key, UploadID: u.UploadID})
}

func partNumber(req *request) (int, error) {
	n, err := strconv.Atoi(req.r.URL.Query().Get("partNumber"))
	if err != nil || n < 1 || n > s3.MaxPartNumber {
		return 0, &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "Part number must be an integer between 1 and 10000, inclusive"}
	}
	return n, nil
}

func (h *Handler) uploadPart(req *request) error {
	n, err := partNumber(req)
	if err != nil {
		return err
	}
	ck, err := checksumInput(req)
	if err != nil {
		return err
	}
	body, err := bodyReader(req)
	if err != nil {
		return err
	}
	p, err := h.engine.UploadPart(ctxOf(req), &s3.UploadPartInput{
		Bucket: req.bucket, Key: req.key, UploadID: req.r.URL.Query().Get("uploadId"), PartNumber: n,
		Body: body, ContentMD5: req.r.Header.Get("Content-MD5"), Checksum: ck,
	})
	if err != nil {
		return err
	}
	req.w.Header().Set("ETag", `"`+p.ETag+`"`)
	writeChecksumHeaders(req.w, p.Checksum)
	req.w.Header().Del("x-amz-checksum-type")
	req.w.WriteHeader(http.StatusOK)
	return nil
}

func (h *Handler) uploadPartCopy(req *request) error {
	n, err := partNumber(req)
	if err != nil {
		return err
	}
	srcBucket, srcKey, srcVersion, err := parseCopySource(req.r.Header.Get("x-amz-copy-source"))
	if err != nil {
		return err
	}
	var rng *s3.ByteRange
	if v := req.r.Header.Get("x-amz-copy-source-range"); v != "" {
		r, ok := s3.ParseRange(v)
		if !ok || r.Start < 0 || r.End < 0 {
			return &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "The x-amz-copy-source-range value must be of the form bytes=first-last where first and last are the zero-based offsets of the first and last bytes to copy"}
		}
		rng = r
	}
	p, src, err := h.engine.UploadPartCopy(ctxOf(req), req.bucket, req.key, req.r.URL.Query().Get("uploadId"), n,
		srcBucket, srcKey, srcVersion, rng, conditions(req.r.Header, "x-amz-copy-source-"))
	if err != nil {
		return err
	}
	if src.VersionID != "" {
		req.w.Header().Set("x-amz-copy-source-version-id", src.VersionID)
	}
	res := copyPartResult{Xmlns: XMLNamespace, ETag: `"` + p.ETag + `"`, LastModified: isoTime(p.LastModified)}
	res.ChecksumCRC32, res.ChecksumCRC32C, res.ChecksumCRC64, res.ChecksumSHA1, res.ChecksumSHA256 = checksumFields(p.Checksum)
	return writeXML(req.w, res)
}

func (h *Handler) completeMultipartUpload(req *request) error {
	var in completeMultipartUpload
	if err := readXML(req, &in); err != nil {
		return err
	}
	parts := make([]s3.CompletedPart, 0, len(in.Parts))
	for _, p := range in.Parts {
		ck := p.ChecksumCRC32 + p.ChecksumCRC32C + p.ChecksumCRC64NVME + p.ChecksumSHA1 + p.ChecksumSHA256
		parts = append(parts, s3.CompletedPart{PartNumber: p.PartNumber, ETag: p.ETag, Checksum: ck})
	}
	expected := ""
	for _, algo := range s3.ChecksumAlgorithms {
		if v := req.r.Header.Get("x-amz-checksum-" + strings.ToLower(algo)); v != "" {
			expected = v
		}
	}
	obj, err := h.engine.CompleteMultipartUpload(ctxOf(req), &s3.CompleteMultipartUploadInput{
		Bucket: req.bucket, Key: req.key, UploadID: req.r.URL.Query().Get("uploadId"), Parts: parts,
		ExpectedChecksum: expected, IfMatch: req.r.Header.Get("If-Match"), IfNoneMatch: req.r.Header.Get("If-None-Match"),
	})
	if err != nil {
		return err
	}
	if obj.VersionID != s3.NullVersionID {
		req.w.Header().Set("x-amz-version-id", obj.VersionID)
	}
	scheme := "http"
	if req.r.TLS != nil {
		scheme = "https"
	}
	res := completeMultipartUploadResult{Xmlns: XMLNamespace, Location: scheme + "://" + req.r.Host + "/" + req.bucket + "/" + urlEncodeKey(req.key),
		Bucket: req.bucket, Key: req.key, ETag: obj.QuotedETag(), ChecksumType: obj.Checksum.Type}
	res.ChecksumCRC32, res.ChecksumCRC32C, res.ChecksumCRC64, res.ChecksumSHA1, res.ChecksumSHA256 = checksumFields(obj.Checksum)
	return writeXML(req.w, res)
}

func (h *Handler) abortMultipartUpload(req *request) error {
	if err := h.engine.AbortMultipartUpload(ctxOf(req), req.bucket, req.key, req.r.URL.Query().Get("uploadId")); err != nil {
		return err
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) listParts(req *request) error {
	q := req.r.URL.Query()
	marker, _ := strconv.Atoi(q.Get("part-number-marker"))
	max := 1000
	if v, err := strconv.Atoi(q.Get("max-parts")); err == nil && v > 0 {
		max = v
	}
	out, err := h.engine.ListParts(ctxOf(req), req.bucket, req.key, q.Get("uploadId"), marker, max)
	if err != nil {
		return err
	}
	ow := h.owner()
	sc := out.Upload.Meta.StorageClass
	if sc == "" {
		sc = "STANDARD"
	}
	res := listPartsResult{Xmlns: XMLNamespace, Bucket: req.bucket, Key: req.key, UploadID: out.Upload.UploadID,
		Initiator: ow, Owner: ow, StorageClass: sc, PartNumberMarker: marker, NextPartNumberMarker: out.NextPartNumberMarker,
		MaxParts: max, IsTruncated: out.IsTruncated, ChecksumAlgorithm: out.Upload.ChecksumAlgorithm, ChecksumType: out.Upload.ChecksumType}
	for _, p := range out.Parts {
		x := partXML{PartNumber: p.PartNumber, LastModified: isoTime(p.LastModified), ETag: `"` + p.ETag + `"`, Size: p.Size}
		x.ChecksumCRC32, x.ChecksumCRC32C, x.ChecksumCRC64NVME, x.ChecksumSHA1, x.ChecksumSHA256 = checksumFields(p.Checksum)
		res.Parts = append(res.Parts, x)
	}
	return writeXML(req.w, res)
}
