// Package integration runs the OpenFlags API (AppConfig, AppConfigData and
// the extension API) behind the real SigV4 middleware, for tests that use
// the official AWS SDK clients.
package integration

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/appconfig"
	"github.com/aws/aws-sdk-go-v2/service/appconfigdata"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/flags/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/flags"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

const (
	// AccessKeyID and SecretAccessKey are the test credential.
	AccessKeyID     = "AKIAOPENFLAGSTEST"
	SecretAccessKey = "openflags-test-secret"
	// Region is the test region.
	Region = "us-east-1"
)

// Server is a running OpenFlags API for tests.
type Server struct {
	URL       string
	Engine    *flags.Engine
	AppConfig *appconfig.Client
	Data      *appconfigdata.Client
}

// NewServer starts the API with SigV4 authentication on a random port.
func NewServer(t *testing.T) *Server {
	t.Helper()
	log := logger.New("integration-test", logger.UncontextualLoggerType)
	engine, err := flags.New(memory.New(), flags.Options{
		Region: Region, AccountID: "123456789012", Secret: []byte("integration-secret"), PollIntervalSeconds: 15,
	})
	require.NoError(t, err)
	creds := credentials.NewMemoryCredentialStore()
	_, err = creds.Import("test", AccessKeyID, SecretAccessKey, Region, "123456789012")
	require.NoError(t, err)

	auth := middleware.Auth(middleware.AuthOptions{
		CredStore: creds, Service: "appconfig", ExpectedRegion: Region,
		ExemptPrefixes: []string{handlers.SDKPrefix},
		WriteError: func(w http.ResponseWriter, code, message string) {
			handlers.WriteError(w, http.StatusForbidden, code, message)
		},
		StrictSigV4Checks: true, EscapedPathSigning: true,
		WithCredential: func(ctx context.Context, c *credentials.Credential) context.Context {
			return flags.WithActor(ctx, c.AccessKeyID)
		},
		Log: log,
	})
	srv := httptest.NewServer(auth(handlers.NewHandler(engine, log, handlers.Options{})))
	t.Cleanup(srv.Close)

	cfg := aws.Config{
		Region:       Region,
		Credentials:  awscreds.NewStaticCredentialsProvider(AccessKeyID, SecretAccessKey, ""),
		BaseEndpoint: aws.String(srv.URL),
	}
	return &Server{
		URL: srv.URL, Engine: engine,
		AppConfig: appconfig.NewFromConfig(cfg),
		Data:      appconfigdata.NewFromConfig(cfg),
	}
}
