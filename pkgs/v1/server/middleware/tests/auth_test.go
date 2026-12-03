package middleware_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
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
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// ---------------------------------------------------------------------------
// Test helpers
// ---------------------------------------------------------------------------

// testCredential is a fixed credential used across all tests.
var testCredential = &credentials.Credential{
	ID:              "test-id",
	Label:           "test",
	AccessKeyID:     "AKIATEST1234567890AB",
	SecretAccessKey: "testsecret1234567890abcdef1234567890abcd",
	Region:          "us-east-1",
	AccountID:       "123456789012",
}

// testLogger creates a logger for tests.
func testLogger() logger.LoggerInterface {
	return logger.New("test", logger.UncontextualLoggerType)
}

// testHandler is a simple handler that responds 200 OK.
func testHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	})
}

// fakeCredStore is a minimal CredentialStore for testing.
type fakeCredStore struct {
	creds map[string]*credentials.Credential
}

func newFakeCredStore(creds ...*credentials.Credential) *fakeCredStore {
	m := &fakeCredStore{creds: make(map[string]*credentials.Credential)}
	for _, c := range creds {
		m.creds[c.AccessKeyID] = c
	}
	return m
}

func (s *fakeCredStore) Create(label, region, accountID string) (*credentials.Credential, error) {
	return nil, fmt.Errorf("not implemented")
}
func (s *fakeCredStore) Import(label, accessKeyID, secretAccessKey, region, accountID string) (*credentials.Credential, error) {
	return nil, fmt.Errorf("not implemented")
}
func (s *fakeCredStore) List() ([]*credentials.Credential, error) {
	return nil, fmt.Errorf("not implemented")
}
func (s *fakeCredStore) Get(id string) (*credentials.Credential, error) {
	return nil, fmt.Errorf("not implemented")
}
func (s *fakeCredStore) GetByAccessKeyID(accessKeyID string) (*credentials.Credential, error) {
	c, ok := s.creds[accessKeyID]
	if !ok {
		return nil, fmt.Errorf("not found: %s", accessKeyID)
	}
	return c, nil
}
func (s *fakeCredStore) Delete(id string) error { return fmt.Errorf("not implemented") }
func (s *fakeCredStore) Close() error           { return nil }

// ssmAuthOpts returns AuthOptions shaped like the SSM server: AWS JSON 1.1
// errors (HTTP 400), strict SigV4 request checks, exempt agent paths.
func ssmAuthOpts(store credentials.CredentialStore) middleware.AuthOptions {
	return middleware.AuthOptions{
		CredStore:         store,
		Service:           "ssm",
		ExpectedRegion:    "us-east-1",
		ExemptPrefixes:    []string{"/agent/", "/v1/data-channel/"},
		WriteError:        writeJSONAuthError,
		StrictSigV4Checks: true,
		Log:               testLogger(),
	}
}

// sqsAuthOpts returns AuthOptions shaped like the SQS server: Query/XML or
// JSON errors (HTTP 403), legacy query auth allowed, no exempt paths.
func sqsAuthOpts(store credentials.CredentialStore) middleware.AuthOptions {
	return middleware.AuthOptions{
		CredStore:            store,
		Service:              "sqs",
		ExpectedRegion:       "us-east-1",
		WriteError:           writeXMLAuthError,
		AllowLegacyQueryAuth: true,
		Log:                  testLogger(),
	}
}

// writeJSONAuthError mirrors the SSM server's AWS JSON 1.1 auth error writer.
func writeJSONAuthError(w http.ResponseWriter, code, message string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.Header().Set("X-Amzn-ErrorType", code)
	w.WriteHeader(http.StatusBadRequest)
	fmt.Fprintf(w, `{"__type":%q,"message":%q}`, code, message)
}

// writeXMLAuthError mirrors the SQS server's Query protocol XML auth error
// writer.
func writeXMLAuthError(w http.ResponseWriter, code, message string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(http.StatusForbidden)
	fmt.Fprintf(w, "%s<ErrorResponse><Type>Sender</Type><Code>%s</Code><Message>%s</Message><RequestId>00000000-0000-0000-0000-000000000000</RequestId></ErrorResponse>",
		"<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n", code, message)
}

// ---------------------------------------------------------------------------
// SigV4 signing helpers (mirrors the middleware's verification logic)
// ---------------------------------------------------------------------------

var (
	testAmzDate = time.Now().UTC().Format("20060102T150405Z")
	testDate    = testAmzDate[:8]
)

const (
	testAlgorithm   = "AWS4-HMAC-SHA256"
	testService     = "ssm"
	testRegion      = "us-east-1"
	testHost        = "example.us-east-1.amazonaws.com"
	testContentType = "application/x-amz-json-1.1"
)

// signSigV4 computes a valid SigV4 signature for the given request parameters.
// This mirrors what the AWS SDK would produce. service selects the credential
// scope ("ssm" or "sqs").
func signSigV4(service, method, path string, query url.Values, headers map[string]string, body []byte, secret string) (authHeader, amzDate, contentHash string) {
	// Compute payload hash
	contentHash = hashHex(body)

	// Ensure required headers are set
	if headers == nil {
		headers = make(map[string]string)
	}
	headers["host"] = testHost
	headers["x-amz-date"] = testAmzDate
	headers["x-amz-content-sha256"] = contentHash

	// Build signed headers list (sorted)
	signedHeaderNames := make([]string, 0, len(headers))
	for k := range headers {
		signedHeaderNames = append(signedHeaderNames, strings.ToLower(k))
	}
	sort.Strings(signedHeaderNames)
	signedHeaders := strings.Join(signedHeaderNames, ";")

	// Build canonical headers
	var canonicalHdr strings.Builder
	for _, name := range signedHeaderNames {
		// Find the header value (case-insensitive lookup)
		var val string
		for k, v := range headers {
			if strings.ToLower(k) == name {
				val = strings.TrimSpace(v)
				break
			}
		}
		canonicalHdr.WriteString(name)
		canonicalHdr.WriteByte(':')
		canonicalHdr.WriteString(val)
		canonicalHdr.WriteByte('\n')
	}

	// Build canonical query string
	canonicalQuery := canonicalQueryStr(query)

	// Build canonical URI
	canonicalURI := canonicalURIForPath(path)

	// Build canonical request
	canonicalRequest := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s",
		method,
		canonicalURI,
		canonicalQuery,
		canonicalHdr.String(),
		signedHeaders,
		contentHash,
	)

	// Build credential scope
	credentialScope := fmt.Sprintf("%s/%s/%s/aws4_request", testDate, testRegion, service)

	// Build string to sign
	stringToSign := fmt.Sprintf("%s\n%s\n%s\n%s",
		testAlgorithm,
		testAmzDate,
		credentialScope,
		hashHex([]byte(canonicalRequest)),
	)

	// Derive signing key
	signingKey := deriveKey(secret, testDate, testRegion, service)

	// Compute signature
	signature := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))

	// Build Authorization header
	authHeader = fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		testAlgorithm,
		testCredential.AccessKeyID,
		credentialScope,
		signedHeaders,
		signature,
	)

	return authHeader, testAmzDate, contentHash
}

func canonicalQueryStr(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	type kv struct{ key, val string }
	var pairs []kv
	for key, vals := range values {
		for _, val := range vals {
			pairs = append(pairs, kv{encodeURI(key), encodeURI(val)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].key != pairs[j].key {
			return pairs[i].key < pairs[j].key
		}
		return pairs[i].val < pairs[j].val
	})
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(p.key)
		b.WriteByte('=')
		b.WriteString(p.val)
	}
	return b.String()
}

func canonicalURIForPath(path string) string {
	if path == "" {
		return "/"
	}
	segments := strings.Split(path, "/")
	for i, seg := range segments {
		segments[i] = encodeURI(seg)
	}
	return strings.Join(segments, "/")
}

func encodeURI(s string) string {
	var b strings.Builder
	for _, c := range s {
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteRune(c)
		} else {
			for _, b2 := range []byte(string(c)) {
				fmt.Fprintf(&b, "%%%02X", b2)
			}
		}
	}
	return b.String()
}

func hashHex(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func hmacSHA256(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}

func deriveKey(secret, date, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), []byte(date))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte(service))
	return hmacSHA256(kService, []byte("aws4_request"))
}

// buildSignedRequest creates an http.Request with a valid SigV4 signature.
func buildSignedRequest(service, method, path string, query url.Values, body []byte, secret string) *http.Request {
	headers := map[string]string{
		"content-type": testContentType,
	}

	authHeader, amzDate, contentHash := signSigV4(service, method, path, query, headers, body, secret)

	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}

	u := &url.URL{
		Path:     path,
		RawQuery: query.Encode(),
	}

	req := httptest.NewRequest(method, u.String(), bodyReader)
	req.Host = testHost
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", contentHash)
	req.Header.Set("Content-Type", testContentType)

	return req
}

// ---------------------------------------------------------------------------
// Tests: Auth middleware with nil store (disabled)
// ---------------------------------------------------------------------------

func TestAuthNilStore(t *testing.T) {
	mw := middleware.Auth(ssmAuthOpts(nil))
	wrapped := mw(testHandler())

	req := httptest.NewRequest("GET", "/", nil)
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "ok", rr.Body.String())
}

// ---------------------------------------------------------------------------
// Tests: SigV4 authentication (SSM shape: strict checks, JSON errors)
// ---------------------------------------------------------------------------

func TestAuthSigV4Success(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(ssmAuthOpts(store))(testHandler())

	body := []byte(`{"Name":"/app/db","Value":"hello"}`)
	query := url.Values{}
	query.Set("Action", "SendMessage")

	req := buildSignedRequest(testService, "POST", "/", query, body, testCredential.SecretAccessKey)
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "ok", rr.Body.String())
}

func TestAuthSigV4GetSuccess(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(ssmAuthOpts(store))(testHandler())

	query := url.Values{}
	query.Set("Action", "ListQueues")

	req := buildSignedRequest(testService, "GET", "/", query, nil, testCredential.SecretAccessKey)
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestAuthSigV4InvalidSignature(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(ssmAuthOpts(store))(testHandler())

	body := []byte(`{"Name":"/app/db","Value":"hello"}`)
	query := url.Values{}
	query.Set("Action", "SendMessage")

	// Sign with a wrong secret
	req := buildSignedRequest(testService, "POST", "/", query, body, "wrongsecret")
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusBadRequest, rr.Code)
	assert.Contains(t, rr.Body.String(), "SignatureDoesNotMatch")
}

func TestAuthSigV4InvalidAccessKey(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(ssmAuthOpts(store))(testHandler())

	body := []byte("{}")
	query := url.Values{}
	query.Set("Action", "ListQueues")

	// Build a request with a non-existent access key ID
	headers := map[string]string{"content-type": testContentType}
	authHeader, amzDate, contentHash := signSigV4(testService, "POST", "/", query, headers, body, testCredential.SecretAccessKey)

	// Replace the access key ID in the auth header with an invalid one
	authHeader = strings.Replace(authHeader, testCredential.AccessKeyID, "AKIAINVALID00000000", 1)

	req := httptest.NewRequest("POST", "/?Action=ListQueues", bytes.NewReader(body))
	req.Host = testHost
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", contentHash)
	req.Header.Set("Content-Type", testContentType)

	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusBadRequest, rr.Code)
	assert.Contains(t, rr.Body.String(), "InvalidClientTokenId")
}

func TestAuthSigV4MalformedAuthHeader(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(ssmAuthOpts(store))(testHandler())

	req := httptest.NewRequest("POST", "/", strings.NewReader("{}"))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=incomplete")
	req.Header.Set("X-Amz-Date", testAmzDate)

	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusBadRequest, rr.Code)
	assert.Contains(t, rr.Body.String(), "IncompleteSignature")
}

func TestAuthSigV4BodyRestoredAfterVerification(t *testing.T) {
	store := newFakeCredStore(testCredential)

	// Handler that reads the body to verify it was restored
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, `{"Name":"/app/db","Value":"hello"}`, string(body))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	})

	wrapped := middleware.Auth(ssmAuthOpts(store))(handler)

	body := []byte(`{"Name":"/app/db","Value":"hello"}`)
	query := url.Values{}
	query.Set("Action", "SendMessage")

	req := buildSignedRequest(testService, "POST", "/", query, body, testCredential.SecretAccessKey)
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestAuthSigV4WithQueryParams(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(ssmAuthOpts(store))(testHandler())

	// Test with multiple query params that need canonical sorting
	query := url.Values{}
	query.Set("Action", "ReceiveMessage")
	query.Set("QueueUrl", "http://example.us-east-1.amazonaws.com/123456789012/my-queue")
	query.Set("MaxNumberOfMessages", "10")
	query.Set("WaitTimeSeconds", "20")

	body := []byte{}
	req := buildSignedRequest(testService, "GET", "/", query, body, testCredential.SecretAccessKey)
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestAuthSigV4TamperedBody(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(ssmAuthOpts(store))(testHandler())

	// Sign one body, but send a different one
	body := []byte(`{"Name":"/app/db","Value":"hello"}`)
	query := url.Values{}
	query.Set("Action", "SendMessage")

	headers := map[string]string{"content-type": testContentType}
	authHeader, amzDate, contentHash := signSigV4(testService, "POST", "/", query, headers, body, testCredential.SecretAccessKey)

	// Send a tampered body
	tamperedBody := []byte(`{"Name":"/app/db","Value":"hacked"}`)
	req := httptest.NewRequest("POST", "/?Action=SendMessage", bytes.NewReader(tamperedBody))
	req.Host = testHost
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", contentHash)
	req.Header.Set("Content-Type", testContentType)

	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	// Should fail because the body hash won't match the X-Amz-Content-Sha256 header
	assert.Equal(t, http.StatusBadRequest, rr.Code)
	assert.Contains(t, rr.Body.String(), "XAmzContentSHA256Mismatch")
}

func TestAuthSigV4WithPath(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(ssmAuthOpts(store))(testHandler())

	// Test with a path like /123456789012/my-queue
	query := url.Values{}
	query.Set("Action", "SendMessage")

	body := []byte(`{"Name":"/app/db","Value":"hello"}`)
	req := buildSignedRequest(testService, "POST", "/123456789012/my-queue", query, body, testCredential.SecretAccessKey)
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestAuthSigV4EscapedPathSigning(t *testing.T) {
	// restJson1 SDKs (AppConfig, Lambda, ...) put ARNs in the path,
	// percent-encoded, and sign the escaped path encoded once more.
	store := newFakeCredStore(testCredential)
	opts := ssmAuthOpts(store)
	opts.EscapedPathSigning = true
	wrapped := middleware.Auth(opts)(testHandler())

	escaped := "/tags/" + url.PathEscape("arn:aws:appconfig:us-east-1:123456789012:application/abc")
	escaped = strings.ReplaceAll(escaped, ":", "%3A")
	authHeader, amzDate, contentHash := signSigV4(testService, "GET", escaped, nil,
		map[string]string{"content-type": testContentType}, nil, testCredential.SecretAccessKey)
	req := httptest.NewRequest("GET", escaped, nil)
	req.Host = testHost
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", contentHash)
	req.Header.Set("Content-Type", testContentType)
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusOK, rr.Code, rr.Body.String())

	// Without the option the same request is rejected.
	rr = httptest.NewRecorder()
	middleware.Auth(ssmAuthOpts(store))(testHandler()).ServeHTTP(rr, req)
	assert.NotEqual(t, http.StatusOK, rr.Code)
}

func TestAuthSigV4WrongService(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(ssmAuthOpts(store))(testHandler())

	req := buildSignedRequest(testService, "POST", "/", url.Values{}, []byte("{}"), testCredential.SecretAccessKey)
	req.Header.Set("Authorization", strings.Replace(req.Header.Get("Authorization"), "/ssm/", "/sqs/", 1))
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusBadRequest, rr.Code)
	assert.Contains(t, rr.Body.String(), "InvalidSignatureException")
}

func TestAuthSigV4RejectsStaleTimestamp(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(ssmAuthOpts(store))(testHandler())

	req := buildSignedRequest(testService, "POST", "/", nil, []byte("{}"), testCredential.SecretAccessKey)
	// A timestamp outside the skew window is rejected even before the
	// signature check, so a captured request cannot be replayed later.
	req.Header.Set("X-Amz-Date", time.Now().UTC().Add(-time.Hour).Format("20060102T150405Z"))

	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusBadRequest, rr.Code)
	assert.Contains(t, rr.Body.String(), "Signature expired")
}

func TestAuthSigV4RequiresSignedTarget(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(ssmAuthOpts(store))(testHandler())

	req := buildSignedRequest(testService, "POST", "/", nil, []byte("{}"), testCredential.SecretAccessKey)
	req.Header.Set("X-Amz-Target", "AmazonSSM.DeleteParameter")

	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusBadRequest, rr.Code)
	assert.Contains(t, rr.Body.String(), "x-amz-target")
}

func TestAuthSigV4SetsCredential(t *testing.T) {
	store := newFakeCredStore(testCredential)
	var gotAccessKey string
	opts := ssmAuthOpts(store)
	opts.WithCredential = func(ctx context.Context, cred *credentials.Credential) context.Context {
		gotAccessKey = cred.AccessKeyID
		return ctx
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	wrapped := middleware.Auth(opts)(handler)

	req := buildSignedRequest(testService, "POST", "/", url.Values{}, []byte("{}"), testCredential.SecretAccessKey)
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, testCredential.AccessKeyID, gotAccessKey)
}

func TestAuthSkipsExemptPrefixes(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(ssmAuthOpts(store))(testHandler())
	for _, path := range []string{"/agent/v1/poll", "/v1/data-channel/sess-1"} {
		rr := httptest.NewRecorder()
		wrapped.ServeHTTP(rr, httptest.NewRequest("POST", path, nil))
		assert.Equal(t, http.StatusOK, rr.Code, path)
	}
}

func TestIsExemptPath(t *testing.T) {
	prefixes := []string{"/agent/", "/v1/data-channel/"}
	assert.True(t, middleware.IsExemptPath("/agent/v1/poll", prefixes))
	assert.True(t, middleware.IsExemptPath("/v1/data-channel/abc", prefixes))
	assert.False(t, middleware.IsExemptPath("/", prefixes))
}

// ---------------------------------------------------------------------------
// Tests: SQS shape (XML errors, legacy query auth)
// ---------------------------------------------------------------------------

func TestAuthSQSRejectsMissingCredentialsWithXML(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(sqsAuthOpts(store))(testHandler())

	req := httptest.NewRequest("GET", "/", nil)
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusForbidden, rr.Code)
	assert.Contains(t, rr.Body.String(), "ErrorResponse")
	assert.Contains(t, rr.Body.String(), "MissingAuthenticationToken")
	assert.Contains(t, rr.Body.String(), "Sender")
	assert.Equal(t, "text/xml", rr.Header().Get("Content-Type"))
}

func TestAuthLegacyQuerySuccess(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(sqsAuthOpts(store))(testHandler())

	// Build a POST request with legacy query params in the body
	form := url.Values{}
	form.Set("Action", "SendMessage")
	form.Set("AWSAccessKeyId", testCredential.AccessKeyID)
	form.Set("AWSSecretAccessKey", testCredential.SecretAccessKey)
	body := form.Encode()

	req := httptest.NewRequest("POST", "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
	assert.Equal(t, "ok", rr.Body.String())
}

func TestAuthLegacyQueryInURL(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(sqsAuthOpts(store))(testHandler())

	// Credentials in URL query string
	u := fmt.Sprintf("/?Action=ListQueues&AWSAccessKeyId=%s&AWSSecretAccessKey=%s",
		testCredential.AccessKeyID, testCredential.SecretAccessKey)
	req := httptest.NewRequest("GET", u, nil)
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestAuthLegacyQueryMissingCredentials(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(sqsAuthOpts(store))(testHandler())

	form := url.Values{}
	form.Set("Action", "ListQueues")
	body := form.Encode()

	req := httptest.NewRequest("POST", "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusForbidden, rr.Code)
	assert.Contains(t, rr.Body.String(), "MissingAuthenticationToken")
}

func TestAuthLegacyQueryInvalidAccessKey(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(sqsAuthOpts(store))(testHandler())

	form := url.Values{}
	form.Set("Action", "ListQueues")
	form.Set("AWSAccessKeyId", "AKIAINVALID00000000")
	form.Set("AWSSecretAccessKey", testCredential.SecretAccessKey)
	body := form.Encode()

	req := httptest.NewRequest("POST", "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusForbidden, rr.Code)
	assert.Contains(t, rr.Body.String(), "InvalidClientTokenId")
}

func TestAuthLegacyQueryWrongSecret(t *testing.T) {
	store := newFakeCredStore(testCredential)
	wrapped := middleware.Auth(sqsAuthOpts(store))(testHandler())

	form := url.Values{}
	form.Set("Action", "ListQueues")
	form.Set("AWSAccessKeyId", testCredential.AccessKeyID)
	form.Set("AWSSecretAccessKey", "wrongsecret")
	body := form.Encode()

	req := httptest.NewRequest("POST", "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusForbidden, rr.Code)
	assert.Contains(t, rr.Body.String(), "SignatureDoesNotMatch")
}

func TestAuthSigV4SQSBodyRestoredAfterVerification(t *testing.T) {
	store := newFakeCredStore(testCredential)

	// Handler that reads the body to verify it was restored
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "Action=SendMessage&MessageBody=hello", string(body))
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	})

	wrapped := middleware.Auth(sqsAuthOpts(store))(handler)

	body := []byte("Action=SendMessage&MessageBody=hello")
	query := url.Values{}
	query.Set("Action", "SendMessage")

	req := buildSignedRequest("sqs", "POST", "/", query, body, testCredential.SecretAccessKey)
	rr := httptest.NewRecorder()
	wrapped.ServeHTTP(rr, req)

	assert.Equal(t, http.StatusOK, rr.Code)
}

func TestAuthAnonymousActions(t *testing.T) {
	store := newFakeCredStore(testCredential)
	opts := sqsAuthOpts(store)
	opts.AllowLegacyQueryAuth = false
	opts.Service = testService
	opts.AnonymousActions = []string{"AssumeRoleWithWebIdentity"}
	var gotBody string
	wrapped := middleware.Auth(opts)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	post := func(body string) *http.Request {
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return req
	}

	t.Run("unsigned allowed action passes with its body", func(t *testing.T) {
		rr := httptest.NewRecorder()
		wrapped.ServeHTTP(rr, post("Action=AssumeRoleWithWebIdentity&WebIdentityToken=x"))
		assert.Equal(t, http.StatusOK, rr.Code)
		assert.Equal(t, "Action=AssumeRoleWithWebIdentity&WebIdentityToken=x", gotBody)
	})
	t.Run("unsigned allowed action in the URL passes", func(t *testing.T) {
		rr := httptest.NewRecorder()
		wrapped.ServeHTTP(rr, httptest.NewRequest("GET", "/?Action=AssumeRoleWithWebIdentity", nil))
		assert.Equal(t, http.StatusOK, rr.Code)
	})
	t.Run("other unsigned actions are refused", func(t *testing.T) {
		rr := httptest.NewRecorder()
		wrapped.ServeHTTP(rr, post("Action=AssumeRole&RoleArn=x"))
		assert.Equal(t, http.StatusForbidden, rr.Code)
		assert.Contains(t, rr.Body.String(), "MissingAuthenticationToken")
	})
	t.Run("a security token alone is not anonymous", func(t *testing.T) {
		req := post("Action=AssumeRoleWithWebIdentity")
		req.Header.Set("X-Amz-Security-Token", "tok")
		rr := httptest.NewRecorder()
		wrapped.ServeHTTP(rr, req)
		assert.Equal(t, http.StatusForbidden, rr.Code)
	})
	t.Run("a bad signature on the allowed action is still refused", func(t *testing.T) {
		query := url.Values{}
		query.Set("Action", "AssumeRoleWithWebIdentity")
		req := buildSignedRequest(testService, "POST", "/", query, []byte("Action=AssumeRoleWithWebIdentity"), "wrongsecret")
		rr := httptest.NewRecorder()
		wrapped.ServeHTTP(rr, req)
		assert.Equal(t, http.StatusForbidden, rr.Code)
		assert.Contains(t, rr.Body.String(), "SignatureDoesNotMatch")
	})
}

func TestAuthAnonymousHook(t *testing.T) {
	store := newFakeCredStore(testCredential)
	opts := sqsAuthOpts(store)
	opts.AllowLegacyQueryAuth = false
	opts.Service = testService
	opts.AllowPresignedURLs = true
	var calls int
	opts.Anonymous = func(r *http.Request) (*http.Request, error) {
		calls++
		if r.URL.Path == "/denied" {
			return nil, &middleware.AuthError{Code: "AccessDenied", Message: "no public grant"}
		}
		return r, nil
	}
	wrapped := middleware.Auth(opts)(testHandler())
	serve := func(req *http.Request) *httptest.ResponseRecorder {
		rr := httptest.NewRecorder()
		wrapped.ServeHTTP(rr, req)
		return rr
	}

	t.Run("unsigned request is authorized by the hook", func(t *testing.T) {
		calls = 0
		assert.Equal(t, http.StatusOK, serve(httptest.NewRequest("GET", "/public", nil)).Code)
		assert.Equal(t, 1, calls)
	})
	t.Run("hook denial is written as access denied", func(t *testing.T) {
		rr := serve(httptest.NewRequest("GET", "/denied", nil))
		assert.Equal(t, http.StatusForbidden, rr.Code)
		assert.Contains(t, rr.Body.String(), "AccessDenied")
	})
	t.Run("requests with credentials never reach the hook", func(t *testing.T) {
		calls = 0
		withToken := httptest.NewRequest("GET", "/public", nil)
		withToken.Header.Set("X-Amz-Security-Token", "tok")
		assert.Equal(t, http.StatusForbidden, serve(withToken).Code)
		for _, q := range []string{"X-Amz-Algorithm=AWS4-HMAC-SHA256", "X-Amz-Credential=x", "X-Amz-Signature=x", "AWSAccessKeyId=x", "Signature=x"} {
			assert.NotEqual(t, http.StatusOK, serve(httptest.NewRequest("GET", "/public?"+q, nil)).Code, q)
		}
		badSig := buildSignedRequest(testService, "GET", "/public", url.Values{}, nil, "wrongsecret")
		rr := serve(badSig)
		assert.Equal(t, http.StatusForbidden, rr.Code)
		assert.Contains(t, rr.Body.String(), "SignatureDoesNotMatch")
		assert.Equal(t, 0, calls)
	})
	t.Run("signed requests are verified as before", func(t *testing.T) {
		calls = 0
		assert.Equal(t, http.StatusOK, serve(buildSignedRequest(testService, "GET", "/denied", url.Values{}, nil, testCredential.SecretAccessKey)).Code)
		assert.Equal(t, 0, calls)
	})
}
