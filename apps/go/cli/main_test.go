package main

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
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
