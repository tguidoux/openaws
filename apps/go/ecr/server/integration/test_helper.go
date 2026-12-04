// Package integration runs the OpenECR API (AWS ECR JSON 1.1 + the OCI
// Distribution endpoint) behind the real SigV4 middleware, for tests that
// use the official AWS SDK client and go-containerregistry.
package integration

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/ecr/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

const (
	// AccessKeyID and SecretAccessKey are the test credential.
	AccessKeyID     = "AKIAOPENECRTEST"
	SecretAccessKey = "openecr-test-secret"
	// Region is the test region.
	Region = "us-east-1"
)

// Server is a running OpenECR API for tests.
type Server struct {
	URL    string
	Engine *ecr.Engine
	ECR    *awsecr.Client
}

// NewServer starts the API with SigV4 authentication on a random port.
func NewServer(t *testing.T) *Server {
	return NewServerWithOptions(t, handlers.Options{})
}

// NewServerWithOptions is NewServer with handler options (registry basic
// auth, create-on-push). opts.KeyAuth defaults to the test credential store.
func NewServerWithOptions(t *testing.T, opts handlers.Options) *Server {
	t.Helper()
	log := logger.New("integration-test", logger.UncontextualLoggerType)
	engine, err := ecr.New(memory.New(), ecr.Options{
		Region: Region, AccountID: "123456789012",
		Secret: []byte("integration-secret"), NodeAddress: "localhost:9400",
		Blobs: blob.NewMemory(),
	})
	require.NoError(t, err)
	creds := credentials.NewMemoryCredentialStore()
	_, err = creds.Import("test", AccessKeyID, SecretAccessKey, Region, "123456789012")
	require.NoError(t, err)

	auth := middleware.Auth(middleware.AuthOptions{
		CredStore: creds, Service: "ecr", ExpectedRegion: Region,
		ExemptPrefixes: []string{handlers.RegistryPrefix},
		WriteError: func(w http.ResponseWriter, code, message string) {
			handlers.WriteError(w, http.StatusForbidden, code, message)
		},
		StrictSigV4Checks: true,
		WithCredential: func(ctx context.Context, c *credentials.Credential) context.Context {
			return handlers.WithCredential(ctx, c)
		},
		Log: log,
	})
	if opts.KeyAuth == nil && opts.CreateOnPush {
		opts.KeyAuth = storeKeyAuth{creds}
	}
	srv := httptest.NewServer(auth(handlers.NewHandler(engine, log, opts)))
	t.Cleanup(srv.Close)

	cfg := aws.Config{
		Region:       Region,
		Credentials:  awscreds.NewStaticCredentialsProvider(AccessKeyID, SecretAccessKey, ""),
		BaseEndpoint: aws.String(srv.URL),
	}
	return &Server{URL: srv.URL, Engine: engine, ECR: awsecr.NewFromConfig(cfg)}
}

// storeKeyAuth authenticates registry basic auth against the test store.
type storeKeyAuth struct{ creds credentials.CredentialStore }

func (a storeKeyAuth) AuthenticateKey(_ context.Context, accessKeyID, secret, _ string) error {
	c, err := a.creds.GetByAccessKeyID(accessKeyID)
	if err != nil {
		return err
	}
	if c.SecretAccessKey != secret {
		return errors.New("invalid secret")
	}
	return nil
}
