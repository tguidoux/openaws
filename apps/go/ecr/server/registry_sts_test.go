package main

import (
	"context"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awscreds "github.com/aws/aws-sdk-go-v2/credentials"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/ecr/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/ecr/blob"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth/iamauthtest"
)

// stsRegistry runs the ECR API and registry with a real OpenIAM and
// registry basic auth, wired like main.go.
type stsRegistry struct {
	iam *iamauthtest.OpenIAM
	url string
}

func newSTSRegistry(t *testing.T) *stsRegistry {
	t.Helper()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine, err := ecr.New(memory.New(), ecr.Options{
		Region: testRegion, AccountID: iamauthtest.Account, Secret: []byte("server-secret"),
		NodeAddress: "localhost:9400", Blobs: blob.NewMemory(),
	})
	require.NoError(t, err)
	o := iamauthtest.New(t)
	enf := o.Enforcement("ecr", resourceMapper(engine))
	creds := credentials.NewMemoryCredentialStore()
	h := handlers.NewHandler(engine, log, handlers.Options{
		RegistryAuth: newRegistryAuthenticator(engine, creds, enf, testRegion, true),
		KeyAuth:      newKeyAuthenticator(creds, enf, true),
	})
	srv := httptest.NewServer(newAuthMiddleware(creds, testRegion, enf, log)(h))
	t.Cleanup(srv.Close)
	_, err = engine.CreateRepository(context.Background(), ecr.CreateRepositoryInput{RepositoryName: "app"})
	require.NoError(t, err)
	return &stsRegistry{iam: o, url: srv.URL}
}

// get sends GET path with basic auth and an optional session token header.
func (s *stsRegistry) get(t *testing.T, path, user, pass, sessionToken string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, s.url+path, nil)
	require.NoError(t, err)
	req.SetBasicAuth(user, pass)
	if sessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", sessionToken)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	return resp.StatusCode
}

func TestRegistryBasicAuthWithWebIdentitySession(t *testing.T) {
	s := newSTSRegistry(t)
	puller := s.iam.Session(t, "puller", "ecr:*")
	tokenOnly := s.iam.Session(t, "token-only", "ecr:GetAuthorizationToken")
	const tags = "/v2/app/tags/list"

	assert.Equal(t, http.StatusOK, s.get(t, tags, puller.AccessKeyID, puller.SecretAccessKey, puller.SessionToken))

	assert.Equal(t, http.StatusUnauthorized, s.get(t, tags, puller.AccessKeyID, puller.SecretAccessKey, ""), "missing session token")
	assert.Equal(t, http.StatusUnauthorized, s.get(t, tags, puller.AccessKeyID, puller.SecretAccessKey, "wrong"), "wrong session token")
	assert.Equal(t, http.StatusForbidden, s.get(t, tags, tokenOnly.AccessKeyID, tokenOnly.SecretAccessKey, tokenOnly.SessionToken), "the role lacks ecr:ListImages")

	s.iam.Advance(2 * time.Hour)
	assert.Equal(t, http.StatusUnauthorized, s.get(t, tags, puller.AccessKeyID, puller.SecretAccessKey, puller.SessionToken), "expired session")
}

func TestRegistryTokenWithWebIdentitySession(t *testing.T) {
	s := newSTSRegistry(t)
	puller := s.iam.Session(t, "puller", "ecr:*")
	login := func(c iamauthtest.Credentials, signingRegion string) (string, error) {
		client := awsecr.NewFromConfig(aws.Config{
			Region: signingRegion, BaseEndpoint: aws.String(s.url),
			Credentials: awscreds.NewStaticCredentialsProvider(c.AccessKeyID, c.SecretAccessKey, c.SessionToken),
		})
		out, err := client.GetAuthorizationToken(context.Background(), &awsecr.GetAuthorizationTokenInput{})
		if err != nil {
			return "", err
		}
		raw, err := base64.StdEncoding.DecodeString(aws.ToString(out.AuthorizationData[0].AuthorizationToken))
		return string(raw), err
	}

	userPass, err := login(puller, testRegion)
	require.NoError(t, err)
	user, pass, _ := strings.Cut(userPass, ":")
	assert.Equal(t, http.StatusOK, s.get(t, "/v2/app/tags/list", user, pass, ""), "the token carries the session token")

	noToken := puller
	noToken.SessionToken = ""
	_, err = login(noToken, testRegion)
	assert.ErrorContains(t, err, "InvalidClientTokenId", "missing session token")

	s.iam.Advance(2 * time.Hour)
	assert.Equal(t, http.StatusUnauthorized, s.get(t, "/v2/app/tags/list", user, pass, ""), "the token ends with the session")
}

func TestRegistryBasicAuthRejectsSessionTokenWithoutOpenIAM(t *testing.T) {
	creds := credentials.NewMemoryCredentialStore()
	cred, err := creds.Create("ci", testRegion, testAccount)
	require.NoError(t, err)
	a := newKeyAuthenticator(creds, nil, true)
	assert.NoError(t, a.AuthenticateKey(context.Background(), cred.AccessKeyID, cred.SecretAccessKey, ""))
	assert.Error(t, a.AuthenticateKey(context.Background(), cred.AccessKeyID, cred.SecretAccessKey, "token"),
		"local keys are long-term: a session token is not theirs")
}
