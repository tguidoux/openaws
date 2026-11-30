package middleware_test

import (
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

func s3AuthOpts() middleware.AuthOptions {
	return middleware.AuthOptions{
		CredStore: newFakeCredStore(testCredential), Service: "s3", ExpectedRegion: testRegion,
		WriteError: writeXMLAuthError, StreamingBody: true, AllowPresignedURLs: true, Log: testLogger(),
	}
}

// signS3 signs a request with an explicit X-Amz-Content-Sha256 value (the
// body is not read, as with S3 streaming uploads).
func signS3(method, path, payloadHash string, amzDate time.Time) (http.Header, string) {
	date := amzDate.Format("20060102T150405Z")
	h := map[string]string{"host": testHost, "x-amz-date": date, "x-amz-content-sha256": payloadHash}
	names := make([]string, 0, len(h))
	for k := range h {
		names = append(names, k)
	}
	sort.Strings(names)
	var canon strings.Builder
	for _, n := range names {
		canon.WriteString(n + ":" + h[n] + "\n")
	}
	signed := strings.Join(names, ";")
	cr := strings.Join([]string{method, canonicalURIForPath(path), "", canon.String(), signed, payloadHash}, "\n")
	scope := fmt.Sprintf("%s/%s/s3/aws4_request", date[:8], testRegion)
	sts := strings.Join([]string{testAlgorithm, date, scope, hashHex([]byte(cr))}, "\n")
	sig := hex.EncodeToString(hmacSHA256(deriveKey(testCredential.SecretAccessKey, date[:8], testRegion, "s3"), []byte(sts)))
	hdr := http.Header{}
	hdr.Set("X-Amz-Date", date)
	hdr.Set("X-Amz-Content-Sha256", payloadHash)
	hdr.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s", testAlgorithm, testCredential.AccessKeyID, scope, signed, sig))
	return hdr, sig
}

// readAll is a handler that reads the whole body and reports read errors.
func readAll(t *testing.T, got *string, info **middleware.SigV4Info) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*info = middleware.SigV4FromContext(r.Context())
		b, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, err.Error())
			return
		}
		*got = string(b)
		w.WriteHeader(http.StatusOK)
	})
}

func TestStreamingBodyVerifiesSignedPayloadHash(t *testing.T) {
	body := strings.Repeat("x", 3<<20) // larger than the 1 MiB buffered limit
	var got string
	var info *middleware.SigV4Info
	h := middleware.Auth(s3AuthOpts())(readAll(t, &got, &info))

	hdr, _ := signS3(http.MethodPut, "/bucket/key", hashHex([]byte(body)), time.Now().UTC())
	req := httptest.NewRequest(http.MethodPut, "/bucket/key", strings.NewReader(body))
	req.Host = testHost
	req.Header = hdr
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Len(t, got, len(body))
	require.NotNil(t, info)
	assert.Equal(t, hashHex([]byte(body)), info.PayloadHash)

	// A tampered body fails the read at EOF.
	req = httptest.NewRequest(http.MethodPut, "/bucket/key", strings.NewReader(body+"!"))
	req.Host = testHost
	req.Header = hdr
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "x-amz-content-sha256")
}

func TestStreamingBodyRequiresContentSHA256(t *testing.T) {
	h := middleware.Auth(s3AuthOpts())(testHandler())
	hdr, _ := signS3(http.MethodGet, "/bucket", middleware.UnsignedPayload, time.Now().UTC())
	hdr.Del("X-Amz-Content-Sha256")
	req := httptest.NewRequest(http.MethodGet, "/bucket", nil)
	req.Host = testHost
	req.Header = hdr
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Contains(t, rec.Body.String(), "InvalidRequest")

	hdr, _ = signS3(http.MethodGet, "/bucket", middleware.UnsignedPayload, time.Now().UTC())
	req = httptest.NewRequest(http.MethodGet, "/bucket", nil)
	req.Host = testHost
	req.Header = hdr
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestChunkedReaderVerifiesSignatures(t *testing.T) {
	var got string
	var info *middleware.SigV4Info
	h := middleware.Auth(s3AuthOpts())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info = middleware.SigV4FromContext(r.Context())
		w.WriteHeader(http.StatusOK)
	}))
	hdr, seed := signS3(http.MethodPut, "/bucket/key", middleware.StreamingSignedPayload, time.Now().UTC())
	req := httptest.NewRequest(http.MethodPut, "/bucket/key", nil)
	req.Host = testHost
	req.Header = hdr
	h.ServeHTTP(httptest.NewRecorder(), req)
	require.NotNil(t, info)
	assert.Equal(t, seed, info.Signature)

	s1 := middleware.ChunkSignature(info, seed, []byte("hello"))
	s2 := middleware.ChunkSignature(info, s1, nil)
	body := "5;chunk-signature=" + s1 + "\r\nhello\r\n0;chunk-signature=" + s2 + "\r\n\r\n"
	cr, err := middleware.NewChunkedReader(strings.NewReader(body), middleware.StreamingSignedPayload, info)
	require.NoError(t, err)
	b, err := io.ReadAll(cr)
	require.NoError(t, err)
	got = string(b)
	assert.Equal(t, "hello", got)

	cr, _ = middleware.NewChunkedReader(strings.NewReader(strings.Replace(body, "hello", "HELLO", 1)), middleware.StreamingSignedPayload, info)
	_, err = io.ReadAll(cr)
	assert.ErrorIs(t, err, middleware.ErrChunkSignature)

	cr, _ = middleware.NewChunkedReader(strings.NewReader("zz\r\n"), middleware.StreamingUnsignedPayloadTrailer, nil)
	_, err = io.ReadAll(cr)
	assert.ErrorIs(t, err, middleware.ErrMalformedChunk)
}

// presign builds a presigned URL for path, valid for expires seconds from
// signedAt.
func presign(method, path string, signedAt time.Time, expires int) string {
	date := signedAt.Format("20060102T150405Z")
	scope := fmt.Sprintf("%s/%s/s3/aws4_request", date[:8], testRegion)
	q := url.Values{}
	q.Set("X-Amz-Algorithm", testAlgorithm)
	q.Set("X-Amz-Credential", testCredential.AccessKeyID+"/"+scope)
	q.Set("X-Amz-Date", date)
	q.Set("X-Amz-Expires", fmt.Sprint(expires))
	q.Set("X-Amz-SignedHeaders", "host")
	cr := strings.Join([]string{method, canonicalURIForPath(path), canonicalQueryStr(q), "host:" + testHost + "\n", "host", middleware.UnsignedPayload}, "\n")
	sts := strings.Join([]string{testAlgorithm, date, scope, hashHex([]byte(cr))}, "\n")
	q.Set("X-Amz-Signature", hex.EncodeToString(hmacSHA256(deriveKey(testCredential.SecretAccessKey, date[:8], testRegion, "s3"), []byte(sts))))
	return path + "?" + q.Encode()
}

func TestPresignedURL(t *testing.T) {
	h := middleware.Auth(s3AuthOpts())(testHandler())
	serve := func(target string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Host = testHost
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	assert.Equal(t, http.StatusOK, serve(presign(http.MethodGet, "/bucket/key", time.Now().UTC(), 60)).Code)

	expired := serve(presign(http.MethodGet, "/bucket/key", time.Now().UTC().Add(-2*time.Minute), 60))
	assert.Equal(t, http.StatusForbidden, expired.Code)
	assert.Contains(t, expired.Body.String(), "expired")

	tampered := strings.Replace(presign(http.MethodGet, "/bucket/key", time.Now().UTC(), 60), "/bucket/key", "/bucket/other", 1)
	assert.Contains(t, serve(tampered).Body.String(), "SignatureDoesNotMatch")

	tooLong := serve(presign(http.MethodGet, "/bucket/key", time.Now().UTC(), 700000))
	assert.Contains(t, tooLong.Body.String(), "AuthorizationQueryParametersError")

	// Presigned URLs are rejected unless enabled.
	opts := s3AuthOpts()
	opts.AllowPresignedURLs = false
	req := httptest.NewRequest(http.MethodGet, presign(http.MethodGet, "/bucket/key", time.Now().UTC(), 60), nil)
	req.Host = testHost
	rec := httptest.NewRecorder()
	middleware.Auth(opts)(testHandler()).ServeHTTP(rec, req)
	assert.Contains(t, rec.Body.String(), "MissingAuthenticationToken")
}
