package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/s3/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
)

const (
	anonAccessKey = "AKIAOPENS3ANON"
	anonSecret    = "opens3-anon-secret"
)

// newAnonymousTestServer serves the S3 API behind the real auth middleware
// with anonymous access on (or off with anonymous=false), and creates the
// buckets public (GetObject to "*"), listable (GetObject + ListBucket to
// "*"), denied (public with an explicit Deny on secret/*), writable
// (PutObject to "*"), admin (every action to "*") and private (no policy),
// each holding index.html.
func newAnonymousTestServer(t *testing.T, anonymous bool) *httptest.Server {
	t.Helper()
	ctx := context.Background()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine := s3.New(memory.New(), s3.Options{Region: "us-east-1", AccountID: "123456789012"})
	policies := map[string]string{
		"public": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::public/*"}]}`,
		"listable": `{"Version":"2012-10-17","Statement":[
			{"Effect":"Allow","Principal":{"AWS":"*"},"Action":"s3:GetObject","Resource":"arn:aws:s3:::listable/*"},
			{"Effect":"Allow","Principal":{"AWS":["*"]},"Action":"s3:ListBucket","Resource":"arn:aws:s3:::listable"}]}`,
		"denied": `{"Version":"2012-10-17","Statement":[
			{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::denied/*"},
			{"Effect":"Deny","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::denied/secret/*"}]}`,
		"writable": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:PutObject","Resource":"arn:aws:s3:::writable/*"}]}`,
		"admin":    `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:*","Resource":["arn:aws:s3:::admin","arn:aws:s3:::admin/*"]}]}`,
		"private":  "",
	}
	for bucket, policy := range policies {
		_, err := engine.CreateBucket(ctx, bucket, "")
		require.NoError(t, err)
		if policy != "" {
			require.NoError(t, engine.PutBucketPolicy(ctx, bucket, policy))
		}
		for _, key := range []string{"index.html", "secret/key.txt"} {
			_, err = engine.PutObject(ctx, &s3.PutObjectInput{Bucket: bucket, Key: key, Body: strings.NewReader("<html>" + bucket + "</html>")})
			require.NoError(t, err)
		}
	}
	creds := credentials.NewMemoryCredentialStore()
	_, err := creds.Import("test", anonAccessKey, anonSecret, "us-east-1", "123456789012")
	require.NoError(t, err)
	anon := anonymousAuthorizer(engine, "us-east-1", "123456789012", nil)
	if !anonymous {
		anon = nil
	}
	api := handlers.NewHandler(engine, log, handlers.Options{})
	srv := httptest.NewServer(requestIDMiddleware(newAuthMiddleware(creds, "us-east-1", nil, anon, log)(api)))
	t.Cleanup(srv.Close)
	return srv
}

// doS3 sends an unsigned request, or a SigV4-signed one when signed.
func doS3(t *testing.T, srv *httptest.Server, method, path, body string, signed bool) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	if signed {
		sum := sha256.Sum256([]byte(body))
		hash := hex.EncodeToString(sum[:])
		req.Header.Set("X-Amz-Content-Sha256", hash)
		cred := aws.Credentials{AccessKeyID: anonAccessKey, SecretAccessKey: anonSecret}
		require.NoError(t, v4.NewSigner().SignHTTP(context.Background(), cred, req, hash, "s3", "us-east-1", time.Now()))
	}
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(b), resp.Header
}

func TestS3AnonymousAccess(t *testing.T) {
	srv := newAnonymousTestServer(t, true)

	for _, tc := range []struct {
		name, method, path, body string
		status                   int
		code                     string
	}{
		{"GetObject allowed by a public policy", "GET", "/public/index.html", "", 200, ""},
		{"HeadObject allowed by a public policy", "HEAD", "/public/index.html", "", 200, ""},
		{"GetObject allowed by an AWS:* principal", "GET", "/listable/index.html", "", 200, ""},
		{"GetObject denied without a policy", "GET", "/private/index.html", "", 403, "AccessDenied"},
		{"HeadObject denied without a policy", "HEAD", "/private/index.html", "", 403, ""},
		{"GetObject denied by an explicit Deny", "GET", "/denied/secret/key.txt", "", 403, "AccessDenied"},
		{"GetObject next to the Deny still allowed", "GET", "/denied/index.html", "", 200, ""},
		{"missing key without ListBucket is 403", "GET", "/public/missing.html", "", 403, "AccessDenied"},
		{"missing key HEAD without ListBucket is 403", "HEAD", "/public/missing.html", "", 403, ""},
		{"missing key with ListBucket is 404", "GET", "/listable/missing.html", "", 404, "NoSuchKey"},
		{"missing key HEAD with ListBucket is 404", "HEAD", "/listable/missing.html", "", 404, ""},
		{"ListObjectsV2 with ListBucket", "GET", "/listable?list-type=2", "", 200, ""},
		{"ListObjects with ListBucket", "GET", "/listable", "", 200, ""},
		{"ListObjectsV2 without ListBucket", "GET", "/public?list-type=2", "", 403, "AccessDenied"},
		{"PutObject denied without a grant", "PUT", "/public/new.html", "x", 403, "AccessDenied"},
		{"PutObject denied without a policy", "PUT", "/private/new.html", "x", 403, "AccessDenied"},
		{"PutObject allowed by a PutObject grant", "PUT", "/writable/new.html", "x", 200, ""},
		{"DeleteObject denied without a grant", "DELETE", "/public/index.html", "", 403, "AccessDenied"},
		{"GetBucketPolicy never anonymous", "GET", "/admin?policy", "", 403, "AccessDenied"},
		{"PutBucketPolicy never anonymous", "PUT", "/admin?policy", `{"Version":"2012-10-17","Statement":[]}`, 403, "AccessDenied"},
		{"DeleteBucketPolicy never anonymous", "DELETE", "/admin?policy", "", 403, "AccessDenied"},
		{"PutBucketAcl never anonymous", "PUT", "/admin?acl", "", 403, "AccessDenied"},
		{"DeleteBucket never anonymous", "DELETE", "/admin", "", 403, "AccessDenied"},
		{"ListBuckets never anonymous", "GET", "/", "", 403, "AccessDenied"},
		{"CreateBucket never anonymous", "PUT", "/newbucket", "", 403, "AccessDenied"},
		{"missing bucket is 403", "GET", "/nobucket/index.html", "", 403, "AccessDenied"},
		{"S3 Control never anonymous", "GET", "/v20180820/tags/arn:aws:s3:::admin", "", 403, ""},
	} {
		status, body, header := doS3(t, srv, tc.method, tc.path, tc.body, false)
		assert.Equal(t, tc.status, status, tc.name)
		if tc.code != "" {
			assert.Contains(t, body, "<Code>"+tc.code+"</Code>", tc.name)
			assert.Contains(t, body, "<RequestId>"+header.Get("x-amz-request-id")+"</RequestId>", tc.name)
		}
		if tc.method == "GET" && tc.status == 200 && strings.HasSuffix(tc.path, ".html") {
			assert.Contains(t, body, "<html>", tc.name)
		}
	}

	_, body, _ := doS3(t, srv, "GET", "/private/index.html", "", false)
	assert.Contains(t, body, "User: anonymous is not authorized to perform: s3:GetObject on resource: arn:aws:s3:::private/index.html")

	// A presigned-looking URL or a security token is never anonymous: it
	// goes through SigV4 verification.
	status, body, _ := doS3(t, srv, "GET", "/public/index.html?X-Amz-Algorithm=AWS4-HMAC-SHA256", "", false)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.NotContains(t, body, "<html>")
	req, err := http.NewRequest("GET", srv.URL+"/public/index.html", nil)
	require.NoError(t, err)
	req.Header.Set("X-Amz-Security-Token", "tok")
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
}

// TestS3SignedRequestsUnchanged checks that signed requests ignore bucket
// policies for "*" (local credentials allow everything) and that bad
// signatures are still rejected, with anonymous access on and off.
func TestS3SignedRequestsUnchanged(t *testing.T) {
	for _, anonymous := range []bool{true, false} {
		srv := newAnonymousTestServer(t, anonymous)
		status, body, _ := doS3(t, srv, "GET", "/private/index.html", "", true)
		assert.Equal(t, http.StatusOK, status)
		assert.Equal(t, "<html>private</html>", body)
		status, body, _ = doS3(t, srv, "GET", "/public/missing.html", "", true)
		assert.Equal(t, http.StatusNotFound, status)
		assert.Contains(t, body, "<Code>NoSuchKey</Code>")
		status, _, _ = doS3(t, srv, "PUT", "/private/new.html", "x", true)
		assert.Equal(t, http.StatusOK, status)
		status, _, _ = doS3(t, srv, "GET", "/private?policy", "", true)
		assert.Equal(t, http.StatusNotFound, status, "NoSuchBucketPolicy")

		req, err := http.NewRequest("GET", srv.URL+"/public/index.html", nil)
		require.NoError(t, err)
		req.Header.Set("X-Amz-Content-Sha256", "UNSIGNED-PAYLOAD")
		require.NoError(t, v4.NewSigner().SignHTTP(context.Background(), aws.Credentials{AccessKeyID: anonAccessKey, SecretAccessKey: "wrong"}, req, "UNSIGNED-PAYLOAD", "s3", "us-east-1", time.Now()))
		resp, err := srv.Client().Do(req)
		require.NoError(t, err)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
		assert.Contains(t, string(b), "SignatureDoesNotMatch", "a public policy never rescues a bad signature")
	}
}

// TestS3AnonymousAccessDisabled checks s3.anonymousAccess: false: unsigned
// requests are rejected by the middleware even with a public policy.
func TestS3AnonymousAccessDisabled(t *testing.T) {
	srv := newAnonymousTestServer(t, false)
	status, body, _ := doS3(t, srv, "GET", "/public/index.html", "", false)
	assert.Equal(t, http.StatusForbidden, status)
	assert.Contains(t, body, "MissingAuthenticationToken")
}

// TestS3AnonymousSDKClient uses the SDK with anonymous credentials
// (unsigned requests, like aws s3 --no-sign-request).
func TestS3AnonymousSDKClient(t *testing.T) {
	srv := newAnonymousTestServer(t, true)
	anon := awss3.NewFromConfig(aws.Config{Region: "us-east-1", BaseEndpoint: aws.String(srv.URL), HTTPClient: srv.Client()},
		func(o *awss3.Options) { o.UsePathStyle = true; o.Credentials = aws.AnonymousCredentials{} })
	ctx := context.Background()
	code := func(err error) string {
		var ae smithy.APIError
		require.ErrorAs(t, err, &ae)
		return ae.ErrorCode()
	}

	out, err := anon.GetObject(ctx, &awss3.GetObjectInput{Bucket: aws.String("public"), Key: aws.String("index.html")})
	require.NoError(t, err)
	body, _ := io.ReadAll(out.Body)
	out.Body.Close()
	assert.Equal(t, "<html>public</html>", string(body))
	_, err = anon.HeadObject(ctx, &awss3.HeadObjectInput{Bucket: aws.String("public"), Key: aws.String("index.html")})
	require.NoError(t, err)
	list, err := anon.ListObjectsV2(ctx, &awss3.ListObjectsV2Input{Bucket: aws.String("listable")})
	require.NoError(t, err)
	assert.Len(t, list.Contents, 2)

	_, err = anon.GetObject(ctx, &awss3.GetObjectInput{Bucket: aws.String("private"), Key: aws.String("index.html")})
	assert.Equal(t, "AccessDenied", code(err))
	_, err = anon.GetObject(ctx, &awss3.GetObjectInput{Bucket: aws.String("public"), Key: aws.String("missing")})
	assert.Equal(t, "AccessDenied", code(err))
	_, err = anon.GetObject(ctx, &awss3.GetObjectInput{Bucket: aws.String("listable"), Key: aws.String("missing")})
	assert.Equal(t, "NoSuchKey", code(err))
	_, err = anon.ListObjectsV2(ctx, &awss3.ListObjectsV2Input{Bucket: aws.String("public")})
	assert.Equal(t, "AccessDenied", code(err))
	_, err = anon.DeleteBucketPolicy(ctx, &awss3.DeleteBucketPolicyInput{Bucket: aws.String("admin")})
	assert.Equal(t, "AccessDenied", code(err))
}

func TestS3AnonymousAccessConfig(t *testing.T) {
	off := false
	assert.True(t, S3Config{}.AnonymousAccessEnabled())
	assert.False(t, S3Config{AnonymousAccess: &off}.AnonymousAccessEnabled())
}
