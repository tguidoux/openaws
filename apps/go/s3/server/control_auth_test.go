package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/smithy-go/encoding/httpbinding"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/s3/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
)

// TestControlTaggingSigV4 sends S3 Control requests signed like the
// aws-sdk-go-v2 s3control client (URI path escaping on, "s3" signing name,
// <account>. host prefix, x-amz-content-sha256) through the real auth
// middleware.
func TestControlTaggingSigV4(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine := s3.New(memory.New(), s3.Options{Region: "us-east-1", AccountID: "123456789012"})
	_, err := engine.CreateBucket(context.Background(), "photos", "")
	require.NoError(t, err)
	creds := credentials.NewMemoryCredentialStore()
	_, err = creds.Import("test", "AKIAOPENS3TEST", "opens3-test-secret", "us-east-1", "123456789012")
	require.NoError(t, err)
	api := handlers.NewHandler(engine, log, handlers.Options{BaseDomains: []string{"localhost"}})
	srv := httptest.NewServer(newAuthMiddleware(creds, "us-east-1", nil, nil, log)(api))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	host := "123456789012.localhost:" + u.Port()

	send := func(method, arn, query, body, secret string) *http.Response {
		t.Helper()
		// The s3control serializer escapes the greedy {ResourceArn+} label
		// (":" -> %3A, "/" kept) and, like the SDK (its endpoint rules
		// disable double encoding), the signer uses that path as is.
		target := srv.URL + "/v20180820/tags/" + httpbinding.EscapePath(arn, false)
		if query != "" {
			target += "?" + query
		}
		req, err := http.NewRequest(method, target, strings.NewReader(body))
		require.NoError(t, err)
		req.Host = host
		req.Header.Set("x-amz-account-id", "123456789012")
		if body != "" {
			req.Header.Set("Content-Type", "application/xml")
		}
		sum := sha256.Sum256([]byte(body))
		hash := hex.EncodeToString(sum[:])
		req.Header.Set("X-Amz-Content-Sha256", hash)
		cred := aws.Credentials{AccessKeyID: "AKIAOPENS3TEST", SecretAccessKey: secret}
		require.NoError(t, v4.NewSigner(func(o *v4.SignerOptions) { o.DisableURIPathEscaping = true }).SignHTTP(context.Background(), cred, req, hash, "s3", "us-east-1", time.Now()))
		resp, err := srv.Client().Do(req)
		require.NoError(t, err)
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	read := func(resp *http.Response) string {
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}

	const secret = "opens3-test-secret"
	resp := send(http.MethodPost, "arn:aws:s3:::photos", "",
		`<TagResourceRequest><Tags><Tag><Key>env</Key><Value>dev</Value></Tag><Tag><Key>team</Key><Value>core</Value></Tag></Tags></TagResourceRequest>`, secret)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, read(resp))

	resp = send(http.MethodGet, "arn:aws:s3:us-east-1:123456789012:bucket/photos", "", "", secret)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	body := read(resp)
	assert.Contains(t, body, "<ListTagsForResourceResult")
	assert.Contains(t, body, "<Tags><Tag><Key>env</Key><Value>dev</Value></Tag><Tag><Key>team</Key><Value>core</Value></Tag></Tags>")

	resp = send(http.MethodDelete, "arn:aws:s3:::photos", "tagKeys=env", "", secret)
	require.Equal(t, http.StatusNoContent, resp.StatusCode, read(resp))
	b, err := engine.GetBucket(context.Background(), "photos")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "core"}, b.Tags)

	// A bad signature gets an S3 Control error document.
	resp = send(http.MethodGet, "arn:aws:s3:::photos", "", "", "wrong-secret")
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	body = read(resp)
	assert.Contains(t, body, "<ErrorResponse><Error><Code>SignatureDoesNotMatch</Code>")
}
