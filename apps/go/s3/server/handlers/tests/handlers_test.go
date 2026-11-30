package tests

import (
	"bytes"
	"crypto/sha256"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/s3/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

func newHandler(opts handlers.Options) (*handlers.Handler, *s3.Engine) {
	e := s3.New(memory.New(), s3.Options{Region: "us-east-1", AccountID: "123456789012"})
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	return handlers.NewHandler(e, log, opts), e
}

func do(h http.Handler, method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, body)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRouting(t *testing.T) {
	cases := map[string]string{
		"GET /":                          "ListBuckets",
		"PUT /b":                         "CreateBucket",
		"GET /b?list-type=2":             "ListObjectsV2",
		"GET /b":                         "ListObjects",
		"GET /b?versions":                "ListObjectVersions",
		"POST /b?delete":                 "DeleteObjects",
		"PUT /b?versioning":              "PutBucketVersioning",
		"GET /b/k/with/slashes":          "GetObject",
		"POST /b/k?uploads":              "CreateMultipartUpload",
		"PUT /b/k?uploadId=1&partNumber=1": "UploadPart",
		"POST /b/k?uploadId=1":           "CompleteMultipartUpload",
		"PUT /b/k?tagging":               "PutObjectTagging",
		"OPTIONS /b/k":                   "PreflightCORS",
	}
	for in, want := range cases {
		method, target, _ := strings.Cut(in, " ")
		assert.Equal(t, want, handlers.Operation(httptest.NewRequest(method, target, nil), nil), in)
	}
	r := httptest.NewRequest(http.MethodPut, "/b/k", nil)
	r.Header.Set("x-amz-copy-source", "/src/key")
	assert.Equal(t, "CopyObject", handlers.Operation(r, nil))
}

func TestVirtualHostedStyle(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "http://photos.s3.localhost:9410/2024/a.jpg", nil)
	bucket, key := handlers.Target(r, []string{"s3.localhost"})
	assert.Equal(t, "photos", bucket)
	assert.Equal(t, "2024/a.jpg", key)
	bucket, key = handlers.Target(r, nil)
	assert.Equal(t, "2024", bucket)
	assert.Equal(t, "a.jpg", key)
}

func TestErrorDocument(t *testing.T) {
	h, _ := newHandler(handlers.Options{})
	rec := do(h, http.MethodGet, "/missing-bucket/key", nil, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "application/xml", rec.Header().Get("Content-Type"))
	body := rec.Body.String()
	assert.Contains(t, body, "<Code>NoSuchBucket</Code>")
	assert.Contains(t, body, "<BucketName>missing-bucket</BucketName>")
	assert.Contains(t, body, "<RequestId>"+rec.Header().Get("x-amz-request-id")+"</RequestId>")

	rec = do(h, http.MethodHead, "/missing-bucket", nil, nil)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Empty(t, rec.Body.String())

	rec = do(h, http.MethodGet, "/b?lifecycle", nil, nil)
	assert.Equal(t, http.StatusNotImplemented, rec.Code)
	rec = do(h, http.MethodPost, "/", nil, nil)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestPutGetWithConditionalsAndRanges(t *testing.T) {
	h, _ := newHandler(handlers.Options{})
	require.Equal(t, http.StatusOK, do(h, http.MethodPut, "/bucket-a", nil, nil).Code)
	rec := do(h, http.MethodPut, "/bucket-a/k.txt", strings.NewReader("0123456789"), map[string]string{
		"Content-Type": "text/plain", "x-amz-meta-color": "blue", "Content-MD5": "eB5eJF1ptWaXm4bijSPyxw==",
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	etag := rec.Header().Get("ETag")
	assert.Equal(t, `"781e5e245d69b566979b86e28d23f2c7"`, etag)

	rec = do(h, http.MethodGet, "/bucket-a/k.txt", nil, map[string]string{"Range": "bytes=2-4"})
	assert.Equal(t, http.StatusPartialContent, rec.Code)
	assert.Equal(t, "234", rec.Body.String())
	assert.Equal(t, "bytes 2-4/10", rec.Header().Get("Content-Range"))
	assert.Equal(t, "blue", rec.Header().Get("x-amz-meta-color"))

	rec = do(h, http.MethodGet, "/bucket-a/k.txt", nil, map[string]string{"Range": "bytes=50-"})
	assert.Equal(t, http.StatusRequestedRangeNotSatisfiable, rec.Code)

	rec = do(h, http.MethodGet, "/bucket-a/k.txt", nil, map[string]string{"If-None-Match": etag})
	assert.Equal(t, http.StatusNotModified, rec.Code)
	rec = do(h, http.MethodGet, "/bucket-a/k.txt", nil, map[string]string{"If-Match": `"nope"`})
	assert.Equal(t, http.StatusPreconditionFailed, rec.Code)

	rec = do(h, http.MethodGet, "/bucket-a/k.txt?response-content-type=application/json", nil, nil)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))

	rec = do(h, http.MethodPut, "/bucket-a/k.txt", strings.NewReader("x"), map[string]string{"If-None-Match": "*"})
	assert.Equal(t, http.StatusPreconditionFailed, rec.Code)

	rec = do(h, http.MethodPut, "/bucket-a/bad", strings.NewReader("x"), map[string]string{"Content-MD5": "eB5eJF1ptWaXm4bijSPyxw=="})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "BadDigest")
}

func TestListObjectsV2EncodingAndTokens(t *testing.T) {
	h, _ := newHandler(handlers.Options{})
	do(h, http.MethodPut, "/bucket-b", nil, nil)
	for _, k := range []string{"a b.txt", "c.txt", "d.txt"} {
		do(h, http.MethodPut, "/bucket-b/"+strings.ReplaceAll(k, " ", "%20"), strings.NewReader("x"), nil)
	}
	rec := do(h, http.MethodGet, "/bucket-b?list-type=2&max-keys=2&encoding-type=url", nil, nil)
	body := rec.Body.String()
	assert.Contains(t, body, "<Key>a%20b.txt</Key>")
	assert.Contains(t, body, "<IsTruncated>true</IsTruncated>")
	assert.Contains(t, body, "<KeyCount>2</KeyCount>")
	start := strings.Index(body, "<NextContinuationToken>") + len("<NextContinuationToken>")
	token := body[start : start+strings.Index(body[start:], "<")]
	rec = do(h, http.MethodGet, "/bucket-b?list-type=2&continuation-token="+token, nil, nil)
	assert.Contains(t, rec.Body.String(), "<Key>d.txt</Key>")
	assert.NotContains(t, rec.Body.String(), "c.txt")
}

func chunkedBody(info *middleware.SigV4Info, chunks []string, trailer string) string {
	body := rebuild(info, chunks)
	prev := info.Signature
	for _, c := range chunks {
		prev = middleware.ChunkSignature(info, prev, []byte(c))
	}
	final := middleware.ChunkSignature(info, prev, nil)
	return body + "0;chunk-signature=" + final + "\r\n" + trailer + "\r\n"
}

func hexLen(n int) string { return strconv.FormatInt(int64(n), 16) }

func rebuild(info *middleware.SigV4Info, chunks []string) string {
	var b strings.Builder
	prev := info.Signature
	for _, c := range chunks {
		sig := middleware.ChunkSignature(info, prev, []byte(c))
		prev = sig
		b.WriteString(hexLen(len(c)) + ";chunk-signature=" + sig + "\r\n" + c + "\r\n")
	}
	return b.String()
}

func TestAWSChunkedSignedUpload(t *testing.T) {
	h, e := newHandler(handlers.Options{})
	do(h, http.MethodPut, "/bucket-c", nil, nil)
	key := sha256.Sum256([]byte("signing-key"))
	info := &middleware.SigV4Info{SigningKey: key[:], AmzDate: "20260101T000000Z", Scope: "20260101/us-east-1/s3/aws4_request", Signature: strings.Repeat("a", 64)}

	body := chunkedBody(info, []string{"hello ", "world"}, "")
	req := httptest.NewRequest(http.MethodPut, "/bucket-c/k", strings.NewReader(body))
	req.Header.Set("X-Amz-Content-Sha256", middleware.StreamingSignedPayload)
	req.Header.Set("Content-Encoding", "aws-chunked")
	req = req.WithContext(middleware.WithSigV4(req.Context(), info))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	obj, err := e.HeadObject(req.Context(), "bucket-c", "k", "")
	require.NoError(t, err)
	assert.Equal(t, int64(11), obj.Size)
	assert.Empty(t, obj.Meta.ContentEncoding)

	tampered := strings.Replace(body, "world", "WORLD", 1)
	req = httptest.NewRequest(http.MethodPut, "/bucket-c/k2", strings.NewReader(tampered))
	req.Header.Set("X-Amz-Content-Sha256", middleware.StreamingSignedPayload)
	req = req.WithContext(middleware.WithSigV4(req.Context(), info))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "SignatureDoesNotMatch")
	_, err = e.HeadObject(req.Context(), "bucket-c", "k2", "")
	assert.True(t, s3.IsCode(err, s3.CodeNoSuchKey))
}

func TestUnsignedTrailerChecksum(t *testing.T) {
	h, _ := newHandler(handlers.Options{})
	do(h, http.MethodPut, "/bucket-d", nil, nil)
	sum := s3.ChecksumOf(s3.ChecksumCRC32, []byte("payload"))
	body := "7\r\npayload\r\n0\r\nx-amz-checksum-crc32:" + sum + "\r\n\r\n"
	headers := map[string]string{"X-Amz-Content-Sha256": middleware.StreamingUnsignedPayloadTrailer, "x-amz-trailer": "x-amz-checksum-crc32", "Content-Encoding": "aws-chunked"}
	rec := do(h, http.MethodPut, "/bucket-d/k", strings.NewReader(body), headers)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, sum, rec.Header().Get("x-amz-checksum-crc32"))

	bad := "7\r\npayload\r\n0\r\nx-amz-checksum-crc32:AAAAAA==\r\n\r\n"
	rec = do(h, http.MethodPut, "/bucket-d/k", strings.NewReader(bad), headers)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "BadDigest")
}

func TestContentSHA256Mismatch(t *testing.T) {
	h, e := newHandler(handlers.Options{})
	do(h, http.MethodPut, "/bucket-e", nil, nil)
	// The middleware's verifying body fails the read on a wrong signed hash.
	rec := do(h, http.MethodPut, "/bucket-e/k", &errReader{err: middleware.ErrContentSHA256Mismatch}, nil)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "XAmzContentSHA256Mismatch")
	_, err := e.HeadObject(httptest.NewRequest("GET", "/", nil).Context(), "bucket-e", "k", "")
	assert.True(t, s3.IsCode(err, s3.CodeNoSuchKey))
}

type errReader struct{ err error }

func (r *errReader) Read([]byte) (int, error) { return 0, r.err }

func TestDeleteObjectsXML(t *testing.T) {
	h, _ := newHandler(handlers.Options{})
	do(h, http.MethodPut, "/bucket-f", nil, nil)
	do(h, http.MethodPut, "/bucket-f/a", strings.NewReader("x"), nil)
	body := `<Delete><Object><Key>a</Key></Object><Object><Key>missing</Key></Object></Delete>`
	rec := do(h, http.MethodPost, "/bucket-f?delete", bytes.NewBufferString(body), nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 2, strings.Count(rec.Body.String(), "<Deleted>"))
	rec = do(h, http.MethodPost, "/bucket-f?delete", strings.NewReader("<not xml"), nil)
	assert.Contains(t, rec.Body.String(), "MalformedXML")
}

func TestCORSPreflight(t *testing.T) {
	h, _ := newHandler(handlers.Options{})
	do(h, http.MethodPut, "/bucket-g", nil, nil)
	cfg := `<CORSConfiguration><CORSRule><AllowedMethod>PUT</AllowedMethod><AllowedOrigin>*</AllowedOrigin><AllowedHeader>*</AllowedHeader><MaxAgeSeconds>60</MaxAgeSeconds></CORSRule></CORSConfiguration>`
	require.Equal(t, http.StatusOK, do(h, http.MethodPut, "/bucket-g?cors", strings.NewReader(cfg), nil).Code)
	rec := do(h, http.MethodOptions, "/bucket-g/k", nil, map[string]string{"Origin": "https://x.dev", "Access-Control-Request-Method": "PUT", "Access-Control-Request-Headers": "content-type"})
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "*", rec.Header().Get("Access-Control-Allow-Origin"))
	assert.Equal(t, "60", rec.Header().Get("Access-Control-Max-Age"))
	rec = do(h, http.MethodOptions, "/bucket-g/k", nil, map[string]string{"Origin": "https://x.dev", "Access-Control-Request-Method": "DELETE"})
	assert.Equal(t, http.StatusForbidden, rec.Code)
}
