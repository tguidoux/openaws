// Package integration runs the OpenS3 API (Amazon S3 REST) behind the real
// SigV4 middleware, for tests that use the official AWS SDK S3 client.
package integration

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/s3/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/s3"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

const (
	// AccessKeyID and SecretAccessKey are the test credential.
	AccessKeyID     = "AKIAOPENS3TEST"
	SecretAccessKey = "opens3-test-secret"
	// Region is the test region.
	Region = "us-east-1"
)

// Server is a running OpenS3 API for tests.
type Server struct {
	URL    string
	Engine *s3.Engine
	S3     *awss3.Client
	Config aws.Config
}

// NewServer starts the API with SigV4 authentication on a random port (TLS
// when tls is true, so SDK flexible checksums use aws-chunked trailers).
func NewServer(t *testing.T, tls bool) *Server {
	t.Helper()
	log := logger.New("integration-test", logger.UncontextualLoggerType, slog.LevelError)
	engine := s3.New(memory.New(), s3.Options{Region: Region, AccountID: "123456789012"})
	creds := credentials.NewMemoryCredentialStore()
	_, err := creds.Import("test", AccessKeyID, SecretAccessKey, Region, "123456789012")
	require.NoError(t, err)

	auth := middleware.Auth(middleware.AuthOptions{
		CredStore: creds, Service: "s3", ExpectedRegion: Region,
		WriteError: func(w http.ResponseWriter, code, message string) {
			handlers.WriteError(w, 403, code, message, "TEST")
		},
		StreamingBody: true, AllowPresignedURLs: true, Log: log,
	})
	api := handlers.NewHandler(engine, log, handlers.Options{})
	authed := auth(api)
	// CORS preflight requests are unauthenticated (as in auth_middleware.go).
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			api.ServeHTTP(w, r)
			return
		}
		authed.ServeHTTP(w, r)
	})
	var srv *httptest.Server
	if tls {
		srv = httptest.NewTLSServer(h)
	} else {
		srv = httptest.NewServer(h)
	}
	t.Cleanup(srv.Close)

	cfg := aws.Config{
		Region:       Region,
		Credentials:  awscreds.NewStaticCredentialsProvider(AccessKeyID, SecretAccessKey, ""),
		BaseEndpoint: aws.String(srv.URL),
		HTTPClient:   srv.Client(),
	}
	client := awss3.NewFromConfig(cfg, func(o *awss3.Options) { o.UsePathStyle = true })
	return &Server{URL: srv.URL, Engine: engine, S3: client, Config: cfg}
}

var bg = context.Background()
