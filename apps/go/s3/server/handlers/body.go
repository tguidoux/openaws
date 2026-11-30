package handlers

import (
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/s3"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// bodyReader returns the decoded request payload: aws-chunked bodies
// (Content-Encoding: aws-chunked, X-Amz-Content-Sha256: STREAMING-*) are
// decoded and their chunk signatures verified.
func bodyReader(req *request) (io.Reader, error) {
	if req.chunked != nil {
		return req.chunked, nil
	}
	mode := req.r.Header.Get("X-Amz-Content-Sha256")
	if !strings.HasPrefix(mode, "STREAMING-") {
		return req.r.Body, nil
	}
	cr, err := middleware.NewChunkedReader(req.r.Body, mode, middleware.SigV4FromContext(req.r.Context()))
	if err != nil {
		return nil, &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: err.Error()}
	}
	req.chunked = cr
	return cr, nil
}

// trailer returns a trailing header of an aws-chunked body (after it was
// read) or the plain header.
func (req *request) trailerOrHeader(name string) string {
	if v := req.r.Header.Get(name); v != "" {
		return v
	}
	if req.chunked != nil {
		return req.chunked.Trailers()[strings.ToLower(name)]
	}
	return ""
}

// checksumInput builds the checksum request of a body: an explicit
// x-amz-checksum-<algo> header, a trailing checksum announced by
// x-amz-trailer, or x-amz-sdk-checksum-algorithm alone (compute only).
func checksumInput(req *request) (*s3.ChecksumInput, error) {
	h := req.r.Header
	for _, algo := range s3.ChecksumAlgorithms {
		name := "x-amz-checksum-" + strings.ToLower(algo)
		if h.Get(name) != "" {
			return &s3.ChecksumInput{Algorithm: algo, Expected: func() string { return h.Get(name) }}, nil
		}
	}
	if t := strings.ToLower(strings.TrimSpace(h.Get("x-amz-trailer"))); t != "" {
		algo := s3.NormalizeChecksumAlgorithm(strings.TrimPrefix(t, "x-amz-checksum-"))
		if algo == "" || !strings.HasPrefix(t, "x-amz-checksum-") {
			return nil, &s3.Error{Code: s3.CodeInvalidRequest, Status: http.StatusBadRequest, Message: "The value specified in the x-amz-trailer header is not supported"}
		}
		return &s3.ChecksumInput{Algorithm: algo, Expected: func() string { return req.trailerOrHeader(t) }}, nil
	}
	if v := h.Get("x-amz-sdk-checksum-algorithm"); v != "" {
		algo := s3.NormalizeChecksumAlgorithm(v)
		if algo == "" {
			return nil, &s3.Error{Code: s3.CodeInvalidRequest, Status: http.StatusBadRequest, Message: "Value for x-amz-sdk-checksum-algorithm header is invalid."}
		}
		return &s3.ChecksumInput{Algorithm: algo}, nil
	}
	return nil, nil
}

// objectMeta reads the user-settable object attributes from the headers.
func objectMeta(h http.Header) s3.ObjectMeta {
	m := s3.ObjectMeta{
		ContentType:        h.Get("Content-Type"),
		ContentEncoding:    stripAWSChunked(h.Get("Content-Encoding")),
		ContentDisposition: h.Get("Content-Disposition"),
		ContentLanguage:    h.Get("Content-Language"),
		CacheControl:       h.Get("Cache-Control"),
		Expires:            h.Get("Expires"),
		StorageClass:       h.Get("x-amz-storage-class"),
		WebsiteRedirect:    h.Get("x-amz-website-redirect-location"),
	}
	if m.ContentType == "" {
		m.ContentType = "binary/octet-stream"
	}
	if m.StorageClass == "STANDARD" {
		m.StorageClass = ""
	}
	for k, v := range h {
		if name, ok := strings.CutPrefix(strings.ToLower(k), "x-amz-meta-"); ok && len(v) > 0 {
			if m.Metadata == nil {
				m.Metadata = map[string]string{}
			}
			m.Metadata[name] = strings.Join(v, ",")
		}
	}
	return m
}

// stripAWSChunked removes the aws-chunked transfer coding from a
// Content-Encoding value (it is not part of the stored object).
func stripAWSChunked(v string) string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" && !strings.EqualFold(p, "aws-chunked") {
			out = append(out, p)
		}
	}
	return strings.Join(out, ",")
}

// validateMetaSize enforces the 2 KB user metadata limit.
func validateMetaSize(m s3.ObjectMeta) error {
	n := 0
	for k, v := range m.Metadata {
		n += len(k) + len(v)
	}
	if n > 2048 {
		return &s3.Error{Code: "MetadataTooLarge", Status: http.StatusBadRequest, Message: "Your metadata headers exceed the maximum allowed metadata size."}
	}
	return nil
}

// writeObjectHeaders writes the metadata headers of an object.
func writeObjectHeaders(w http.ResponseWriter, o *s3.Object, checksumMode bool) {
	h := w.Header()
	h.Set("ETag", o.QuotedETag())
	h.Set("Last-Modified", o.LastModified.Format(http.TimeFormat))
	h.Set("Accept-Ranges", "bytes")
	if o.VersionID != "" && o.VersionID != s3.NullVersionID {
		h.Set("x-amz-version-id", o.VersionID)
	} else if o.VersionID == s3.NullVersionID {
		h.Set("x-amz-version-id", s3.NullVersionID)
	}
	setIf := func(k, v string) {
		if v != "" {
			h.Set(k, v)
		}
	}
	setIf("Content-Type", o.Meta.ContentType)
	setIf("Content-Encoding", o.Meta.ContentEncoding)
	setIf("Content-Disposition", o.Meta.ContentDisposition)
	setIf("Content-Language", o.Meta.ContentLanguage)
	setIf("Cache-Control", o.Meta.CacheControl)
	setIf("Expires", o.Meta.Expires)
	setIf("x-amz-website-redirect-location", o.Meta.WebsiteRedirect)
	if o.Meta.StorageClass != "" {
		h.Set("x-amz-storage-class", o.Meta.StorageClass)
	}
	for k, v := range o.Meta.Metadata {
		h.Set("x-amz-meta-"+k, v)
	}
	if len(o.Tags) > 0 {
		h.Set("x-amz-tagging-count", strconv.Itoa(len(o.Tags)))
	}
	if o.PartsCount > 0 {
		h.Set("x-amz-mp-parts-count", strconv.Itoa(o.PartsCount))
	}
	if checksumMode && o.Checksum.Value != "" {
		h.Set("x-amz-checksum-"+strings.ToLower(o.Checksum.Algorithm), o.Checksum.Value)
		h.Set("x-amz-checksum-type", o.Checksum.Type)
	}
}

// writeChecksumHeaders echoes the stored checksum on writes.
func writeChecksumHeaders(w http.ResponseWriter, ck s3.Checksum) {
	if ck.Value == "" {
		return
	}
	w.Header().Set("x-amz-checksum-"+strings.ToLower(ck.Algorithm), ck.Value)
	w.Header().Set("x-amz-checksum-type", ck.Type)
}

// conditions reads the If-* read preconditions (prefix "" or
// "x-amz-copy-source-").
func conditions(h http.Header, prefix string) s3.Conditions {
	c := s3.Conditions{IfMatch: h.Get(prefix + "If-Match"), IfNoneMatch: h.Get(prefix + "If-None-Match")}
	if t, err := http.ParseTime(h.Get(prefix + "If-Modified-Since")); err == nil {
		c.IfModifiedSince = &t
	}
	if t, err := http.ParseTime(h.Get(prefix + "If-Unmodified-Since")); err == nil {
		c.IfUnmodifiedSince = &t
	}
	return c
}

// parseTagging parses the x-amz-tagging header (URL-encoded key=value).
func parseTagging(v string) (map[string]string, error) {
	if v == "" {
		return nil, nil
	}
	tags := map[string]string{}
	for _, pair := range strings.Split(v, "&") {
		if pair == "" {
			continue
		}
		k, val, _ := strings.Cut(pair, "=")
		key, err1 := urlUnescape(k)
		value, err2 := urlUnescape(val)
		if err1 != nil || err2 != nil {
			return nil, &s3.Error{Code: s3.CodeInvalidArgument, Status: http.StatusBadRequest, Message: "The header 'x-amz-tagging' shall be encoded as UTF-8 then URLEncoded URL query parameters without tag name duplicates."}
		}
		if _, dup := tags[key]; dup {
			return nil, &s3.Error{Code: s3.CodeInvalidTag, Status: http.StatusBadRequest, Message: "Cannot provide multiple Tags with the same key"}
		}
		tags[key] = value
	}
	return tags, nil
}

func urlUnescape(s string) (string, error) { return url.QueryUnescape(s) }

func isoTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
