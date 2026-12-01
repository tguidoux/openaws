package handlers

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/s3"
)

// queryOverrides are the GetObject response-header overrides.
var queryOverrides = map[string]string{
	"response-content-type":        "Content-Type",
	"response-content-language":    "Content-Language",
	"response-expires":             "Expires",
	"response-cache-control":       "Cache-Control",
	"response-content-disposition": "Content-Disposition",
	"response-content-encoding":    "Content-Encoding",
}

func (h *Handler) putObject(req *request) error {
	meta := objectMeta(req.r.Header)
	if err := validateMetaSize(meta); err != nil {
		return err
	}
	tags, err := parseTagging(req.r.Header.Get("x-amz-tagging"))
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
	obj, err := h.engine.PutObject(ctxOf(req), &s3.PutObjectInput{
		Bucket: req.bucket, Key: req.key, Body: body, Meta: meta, Tags: tags, Checksum: ck,
		ContentMD5: req.r.Header.Get("Content-MD5"),
		IfMatch:    req.r.Header.Get("If-Match"), IfNoneMatch: req.r.Header.Get("If-None-Match"),
	})
	if err != nil {
		return err
	}
	req.w.Header().Set("ETag", obj.QuotedETag())
	if obj.VersionID != s3.NullVersionID {
		req.w.Header().Set("x-amz-version-id", obj.VersionID)
	}
	writeChecksumHeaders(req.w, obj.Checksum)
	req.w.WriteHeader(http.StatusOK)
	return nil
}

// writeDeleteMarkerHeaders reports a delete marker on a failed read.
func writeDeleteMarkerHeaders(w http.ResponseWriter, obj *s3.Object) {
	if obj != nil && obj.DeleteMarker {
		w.Header().Set("x-amz-delete-marker", "true")
		w.Header().Set("x-amz-version-id", obj.VersionID)
		w.Header().Set("Last-Modified", obj.LastModified.Format(http.TimeFormat))
	}
}

func (h *Handler) lookupObject(req *request) (*s3.Object, error) {
	obj, err := h.engine.HeadObject(ctxOf(req), req.bucket, req.key, req.r.URL.Query().Get("versionId"))
	if err != nil {
		writeDeleteMarkerHeaders(req.w, obj)
		return nil, err
	}
	if err := conditions(req.r.Header, "").Check(obj); err != nil {
		if s3.AsError(err).Code == s3.CodeNotModified {
			req.w.Header().Set("ETag", obj.QuotedETag())
			req.w.Header().Set("Last-Modified", obj.LastModified.Format(http.TimeFormat))
		}
		return nil, err
	}
	return obj, nil
}

// readSpan resolves the byte span of a GET/HEAD (Range or partNumber).
func readSpan(req *request, obj *s3.Object) (start, length int64, partial bool, err error) {
	q := req.r.URL.Query()
	if pn := q.Get("partNumber"); pn != "" {
		n, perr := strconv.Atoi(pn)
		if perr != nil || n < 1 || n > s3.MaxPartNumber {
			return 0, 0, false, &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "Part number must be an integer between 1 and 10000, inclusive"}
		}
		if req.r.Header.Get("Range") != "" {
			return 0, 0, false, &s3.Error{Code: s3.CodeInvalidRequest, Status: http.StatusBadRequest, Message: "Cannot specify both Range header and partNumber query parameter"}
		}
		start, length, err = obj.PartRange(n)
		return start, length, obj.PartsCount > 0, err
	}
	if rh := req.r.Header.Get("Range"); rh != "" {
		if rng, ok := s3.ParseRange(rh); ok {
			start, length, rerr := rng.Resolve(obj.Size)
			if rerr != nil {
				req.w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", obj.Size))
				return 0, 0, false, s3.ErrInvalidRange()
			}
			return start, length, true, nil
		}
	}
	return 0, obj.Size, false, nil
}

func (h *Handler) writeReadHeaders(req *request, obj *s3.Object, start, length int64, partial bool) {
	writeObjectHeaders(req.w, obj, strings.EqualFold(req.r.Header.Get("x-amz-checksum-mode"), "ENABLED") && !partial)
	q := req.r.URL.Query()
	for param, header := range queryOverrides {
		if v := q.Get(param); v != "" {
			req.w.Header().Set(header, v)
		}
	}
	if obj.VersionID == s3.NullVersionID {
		req.w.Header().Del("x-amz-version-id")
		if q.Get("versionId") == s3.NullVersionID {
			req.w.Header().Set("x-amz-version-id", s3.NullVersionID)
		}
	}
	req.w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	if partial {
		req.w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+length-1, obj.Size))
	}
}

func (h *Handler) getObject(req *request) error {
	obj, err := h.lookupObject(req)
	if err != nil {
		return err
	}
	start, length, partial, err := readSpan(req, obj)
	if err != nil {
		return err
	}
	body, err := h.engine.OpenObject(obj)
	if err != nil {
		return err
	}
	defer body.Close()
	if start > 0 {
		if _, err := body.Seek(start, io.SeekStart); err != nil {
			return err
		}
	}
	h.writeReadHeaders(req, obj, start, length, partial)
	status := http.StatusOK
	if partial {
		status = http.StatusPartialContent
	}
	req.w.WriteHeader(status)
	if _, err := io.CopyN(req.w, body, length); err != nil {
		h.log.Warningf("GetObject %s/%s: client write failed: %v", req.bucket, req.key, err)
	}
	return nil
}

func (h *Handler) headObject(req *request) error {
	obj, err := h.lookupObject(req)
	if err != nil {
		return err
	}
	start, length, partial, err := readSpan(req, obj)
	if err != nil {
		return err
	}
	h.writeReadHeaders(req, obj, start, length, partial)
	if partial {
		req.w.WriteHeader(http.StatusPartialContent)
	} else {
		req.w.WriteHeader(http.StatusOK)
	}
	return nil
}

func (h *Handler) deleteObject(req *request) error {
	res, err := h.engine.DeleteObject(ctxOf(req), req.bucket, req.key, req.r.URL.Query().Get("versionId"), req.r.Header.Get("If-Match"))
	if err != nil {
		if s3.IsCode(err, s3.CodeNoSuchKey) && req.r.Header.Get("If-Match") == "" {
			req.w.WriteHeader(http.StatusNoContent)
			return nil
		}
		return err
	}
	if res.DeleteMarker {
		req.w.Header().Set("x-amz-delete-marker", "true")
	}
	if res.VersionID != "" {
		req.w.Header().Set("x-amz-version-id", res.VersionID)
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

// ParseCopySource parses x-amz-copy-source ("/bucket/key?versionId=...",
// URL-encoded).
func ParseCopySource(v string) (bucket, key, versionID string, err error) {
	path, query, _ := strings.Cut(v, "?")
	path, uerr := url.PathUnescape(strings.TrimPrefix(path, "/"))
	if uerr != nil {
		return "", "", "", &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "Invalid copy source encoding"}
	}
	bucket, key, ok := strings.Cut(path, "/")
	if !ok || bucket == "" || key == "" {
		return "", "", "", &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "Copy Source must mention the source bucket and key: sourcebucket/sourcekey"}
	}
	if query != "" {
		values, _ := url.ParseQuery(query)
		versionID = values.Get("versionId")
	}
	return bucket, key, versionID, nil
}

func checksumFields(ck s3.Checksum) (crc32, crc32c, crc64, sha1, sha256 string) {
	switch ck.Algorithm {
	case s3.ChecksumCRC32:
		crc32 = ck.Value
	case s3.ChecksumCRC32C:
		crc32c = ck.Value
	case s3.ChecksumCRC64NVME:
		crc64 = ck.Value
	case s3.ChecksumSHA1:
		sha1 = ck.Value
	case s3.ChecksumSHA256:
		sha256 = ck.Value
	}
	return
}

func (h *Handler) copyObject(req *request) error {
	srcBucket, srcKey, srcVersion, err := ParseCopySource(req.r.Header.Get("x-amz-copy-source"))
	if err != nil {
		return err
	}
	in := &s3.CopyObjectInput{SrcBucket: srcBucket, SrcKey: srcKey, SrcVersionID: srcVersion, Bucket: req.bucket, Key: req.key,
		Conditions: conditions(req.r.Header, "x-amz-copy-source-")}
	switch d := req.r.Header.Get("x-amz-metadata-directive"); d {
	case "", "COPY":
	case "REPLACE":
		in.ReplaceMetadata = true
		in.Meta = objectMeta(req.r.Header)
		if err := validateMetaSize(in.Meta); err != nil {
			return err
		}
	default:
		return &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "Unknown metadata directive."}
	}
	switch d := req.r.Header.Get("x-amz-tagging-directive"); d {
	case "", "COPY":
	case "REPLACE":
		in.ReplaceTags = true
		if in.Tags, err = parseTagging(req.r.Header.Get("x-amz-tagging")); err != nil {
			return err
		}
	default:
		return &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "Unknown tagging directive."}
	}
	if sc := req.r.Header.Get("x-amz-storage-class"); sc != "" && !in.ReplaceMetadata {
		in.ReplaceMetadata = true
		src, err := h.engine.HeadObject(ctxOf(req), srcBucket, srcKey, srcVersion)
		if err != nil {
			return err
		}
		in.Meta = src.Meta
		in.Meta.StorageClass = sc
		if sc == "STANDARD" {
			in.Meta.StorageClass = ""
		}
	}
	if v := req.r.Header.Get("x-amz-checksum-algorithm"); v != "" {
		if in.ChecksumAlgorithm = s3.NormalizeChecksumAlgorithm(v); in.ChecksumAlgorithm == "" {
			return &s3.Error{Code: s3.CodeInvalidRequest, Status: http.StatusBadRequest, Message: "Checksum algorithm provided is unsupported."}
		}
	}
	obj, src, err := h.engine.CopyObject(ctxOf(req), in)
	if err != nil {
		return err
	}
	if src.VersionID != "" {
		req.w.Header().Set("x-amz-copy-source-version-id", src.VersionID)
	}
	if obj.VersionID != s3.NullVersionID {
		req.w.Header().Set("x-amz-version-id", obj.VersionID)
	}
	res := copyObjectResult{Xmlns: XMLNamespace, ETag: obj.QuotedETag(), LastModified: isoTime(obj.LastModified), ChecksumType: obj.Checksum.Type}
	res.ChecksumCRC32, res.ChecksumCRC32C, res.ChecksumCRC64, res.ChecksumSHA1, res.ChecksumSHA256 = checksumFields(obj.Checksum)
	return writeXML(req.w, res)
}

func (h *Handler) getObjectTagging(req *request) error {
	obj, err := h.engine.GetObjectTagging(ctxOf(req), req.bucket, req.key, req.r.URL.Query().Get("versionId"))
	if err != nil {
		return err
	}
	if obj.VersionID != s3.NullVersionID {
		req.w.Header().Set("x-amz-version-id", obj.VersionID)
	}
	return writeXML(req.w, tagging{Xmlns: XMLNamespace, TagSet: tagsToXML(obj.Tags)})
}

func (h *Handler) putObjectTagging(req *request) error {
	tags, err := readTagging(req)
	if err != nil {
		return err
	}
	obj, err := h.engine.PutObjectTagging(ctxOf(req), req.bucket, req.key, req.r.URL.Query().Get("versionId"), tags)
	if err != nil {
		return err
	}
	if obj.VersionID != s3.NullVersionID {
		req.w.Header().Set("x-amz-version-id", obj.VersionID)
	}
	req.w.WriteHeader(http.StatusOK)
	return nil
}

func (h *Handler) deleteObjectTagging(req *request) error {
	obj, err := h.engine.PutObjectTagging(ctxOf(req), req.bucket, req.key, req.r.URL.Query().Get("versionId"), nil)
	if err != nil {
		return err
	}
	if obj.VersionID != s3.NullVersionID {
		req.w.Header().Set("x-amz-version-id", obj.VersionID)
	}
	req.w.WriteHeader(http.StatusNoContent)
	return nil
}

func (h *Handler) getObjectACL(req *request) error {
	if _, err := h.engine.HeadObject(ctxOf(req), req.bucket, req.key, req.r.URL.Query().Get("versionId")); err != nil {
		return err
	}
	return writeXML(req.w, h.fullControlACL())
}

func (h *Handler) getObjectAttributes(req *request) error {
	obj, err := h.engine.HeadObject(ctxOf(req), req.bucket, req.key, req.r.URL.Query().Get("versionId"))
	if err != nil {
		writeDeleteMarkerHeaders(req.w, obj)
		return err
	}
	attrs := map[string]bool{}
	for _, v := range req.r.Header.Values("x-amz-object-attributes") {
		for _, a := range strings.Split(v, ",") {
			attrs[strings.TrimSpace(a)] = true
		}
	}
	if len(attrs) == 0 {
		return &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "Invalid attribute name specified."}
	}
	res := objectAttributes{Xmlns: XMLNamespace}
	if attrs["ETag"] {
		res.ETag = obj.ETag
	}
	if attrs["StorageClass"] {
		res.StorageClass = obj.StorageClassOrDefault()
	}
	if attrs["ObjectSize"] {
		size := obj.Size
		res.ObjectSize = &size
	}
	if attrs["Checksum"] && obj.Checksum.Value != "" {
		c := &checksumXML{ChecksumType: obj.Checksum.Type}
		c.ChecksumCRC32, c.ChecksumCRC32C, c.ChecksumCRC64NVME, c.ChecksumSHA1, c.ChecksumSHA256 = checksumFields(obj.Checksum)
		res.Checksum = c
	}
	if attrs["ObjectParts"] && obj.PartsCount > 0 {
		res.ObjectParts = &objectParts{TotalPartsCount: obj.PartsCount}
	}
	if obj.VersionID != s3.NullVersionID {
		req.w.Header().Set("x-amz-version-id", obj.VersionID)
	}
	req.w.Header().Set("Last-Modified", obj.LastModified.Format(http.TimeFormat))
	return writeXML(req.w, res)
}
