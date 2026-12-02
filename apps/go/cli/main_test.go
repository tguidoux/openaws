package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

const token = "cli-test-token"

func newService(t *testing.T) (string, credentials.CredentialStore) {
	t.Helper()
	store := credentials.NewMemoryCredentialStore()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	srv := httptest.NewServer(admin.New(admin.Config{Token: token}, admin.Info{Service: "sqs", Region: "us-east-1"}, store, log))
	t.Cleanup(srv.Close)
	return srv.URL, store
}

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestCredentialsCreateListDelete(t *testing.T) {
	url, store := newService(t)
	getenv := env(map[string]string{"OPENAWS_TOKEN": token})

	var out bytes.Buffer
	require.NoError(t, run([]string{"credentials", "create", "--endpoint", url, "--label", "ci"}, &out, getenv))
	assert.Contains(t, out.String(), "export AWS_ACCESS_KEY_ID=AKIA")
	creds, _ := store.List()
	require.Len(t, creds, 1)
	assert.Equal(t, "ci", creds[0].Label)

	out.Reset()
	require.NoError(t, run([]string{"credentials", "list", "--endpoint", url}, &out, getenv))
	assert.Contains(t, out.String(), creds[0].AccessKeyID)
	full, _ := store.GetByAccessKeyID(creds[0].AccessKeyID)
	assert.NotContains(t, out.String(), full.SecretAccessKey, "list never prints secrets")

	out.Reset()
	require.NoError(t, run([]string{"credentials", "delete", "--endpoint", url, creds[0].ID}, &out, getenv))
	creds, _ = store.List()
	assert.Empty(t, creds)
}

func TestCreateOnSeveralServicesSharesOneKey(t *testing.T) {
	url1, store1 := newService(t)
	url2, store2 := newService(t)
	var out bytes.Buffer
	require.NoError(t, run([]string{"credentials", "create", "--token", token, "--endpoint", url1, "--endpoint", url2}, &out, env(nil)))
	c1, _ := store1.List()
	c2, _ := store2.List()
	require.Len(t, c1, 1)
	require.Len(t, c2, 1)
	assert.Equal(t, c1[0].AccessKeyID, c2[0].AccessKeyID)
}

func TestErrors(t *testing.T) {
	url, _ := newService(t)
	var out bytes.Buffer
	assert.ErrorContains(t, run([]string{"credentials", "list", "--endpoint", url}, &out, env(nil)), "token is required")
	assert.ErrorContains(t, run([]string{"credentials", "list", "--endpoint", url, "--token", "bad"}, &out, env(nil)), "401")
	assert.ErrorContains(t, run([]string{"credentials", "list"}, &out, env(nil)), "--endpoint is required")
	assert.ErrorContains(t, run([]string{"nope"}, &out, env(nil)), "unknown command")
	assert.ErrorContains(t, run([]string{"services", "--token", token}, &out, env(nil)), "--console is required")
}

func TestOnboardCallsConsole(t *testing.T) {
	var gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"credential":{"accessKeyId":"AKIAX","secretAccessKey":"s","region":"us-east-1"},"services":[{"service":"sqs","ok":true,"message":"access key created"}]}`))
	}))
	defer srv.Close()

	var out bytes.Buffer
	require.NoError(t, run([]string{"onboard", "--console", srv.URL, "--password", "correct horse battery", "--display-name", "Acme"}, &out, env(map[string]string{"OPENAWS_TOKEN": token})))
	assert.Equal(t, "Bearer "+token, gotAuth)
	assert.Contains(t, gotBody, `"displayName":"Acme"`)
	assert.Contains(t, gotBody, `"createKey":true`)
	assert.Contains(t, out.String(), "export AWS_ACCESS_KEY_ID=AKIAX")
	assert.Contains(t, out.String(), "sqs")
}

func TestHelp(t *testing.T) {
	var out bytes.Buffer
	require.NoError(t, run(nil, &out, env(nil)))
	assert.Contains(t, out.String(), "openaws credentials list")
}

func TestIAMPutOIDCJWKSSignsRequest(t *testing.T) {
	store := credentials.NewMemoryCredentialStore()
	_, err := store.Import("cli", "AKIACLITEST000000001", "cli-test-secret", "us-east-1", "123456789012")
	require.NoError(t, err)
	var form url.Values
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		form = r.PostForm
		_, _ = w.Write([]byte("<PutOpenIDConnectProviderJWKSResponse/>"))
	})
	srv := httptest.NewServer(middleware.Auth(middleware.AuthOptions{
		CredStore: store, Service: "iam", StrictSigV4Checks: true,
		WriteError: func(w http.ResponseWriter, code, msg string) { http.Error(w, code+": "+msg, http.StatusForbidden) },
		Log:        logger.New("test", logger.UncontextualLoggerType, slog.LevelError),
	})(api))
	defer srv.Close()
	for k, v := range map[string]string{
		"AWS_ACCESS_KEY_ID": "AKIACLITEST000000001", "AWS_SECRET_ACCESS_KEY": "cli-test-secret", "AWS_SESSION_TOKEN": "",
		"AWS_PROFILE": "", "AWS_CONFIG_FILE": os.DevNull, "AWS_SHARED_CREDENTIALS_FILE": os.DevNull, "AWS_REGION": "us-east-1",
	} {
		t.Setenv(k, v)
	}
	const arn = "arn:aws:iam::123456789012:oidc-provider/k8s.example.com"
	var out bytes.Buffer
	err = runPutOIDCJWKS(context.Background(), []string{"--endpoint", srv.URL, "--provider-arn", arn, "--jwks-file", "-"},
		&out, strings.NewReader(`{"keys":[{"kid":"k"}]}`+"\n"), env(nil))
	require.NoError(t, err)
	assert.Equal(t, "PutOpenIDConnectProviderJWKS", form.Get("Action"))
	assert.Equal(t, arn, form.Get("OpenIDConnectProviderArn"))
	assert.Equal(t, `{"keys":[{"kid":"k"}]}`, form.Get("JWKS"))
	assert.Contains(t, out.String(), "Uploaded the signing keys")

	t.Setenv("AWS_SECRET_ACCESS_KEY", "wrong")
	err = runPutOIDCJWKS(context.Background(), []string{"--endpoint", srv.URL, "--provider-arn", arn, "--jwks-file", "-"},
		&out, strings.NewReader("{}"), env(nil))
	require.ErrorContains(t, err, "SignatureDoesNotMatch")

	require.ErrorContains(t, run([]string{"iam", "put-oidc-jwks"}, &out, env(nil)), "required")
}
