package tests

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/iam/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

func TestPagesRender(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	creds := credentials.NewMemoryCredentialStore()
	engine := iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: "123456789012", RootCredentials: creds})
	_, err := engine.CreateUser(iam.CreateUserInput{UserName: "alice"})
	require.NoError(t, err)
	srv := openUI(ui.NewServer(0, engine, creds, "http://localhost:9380", "us-east-1", "123456789012", true, log))
	for path, want := range map[string]string{
		"/": "<h1>Dashboard</h1>", "/users": "alice", "/users/alice": "alice", "/groups": "Groups", "/roles": "Roles",
		"/policies": "AdministratorAccess", "/simulator": "Simulator", "/credentials": "Credentials", "/metrics": "Metrics",
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), want, path)
	}
}

func TestAttachPolicyFromUI(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine := iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: "123456789012"})
	_, err := engine.CreateUser(iam.CreateUserInput{UserName: "alice"})
	require.NoError(t, err)
	srv := openUI(ui.NewServer(0, engine, credentials.NewMemoryCredentialStore(), "http://localhost:9380", "us-east-1", "123456789012", false, log))

	form := url.Values{"arn": {"arn:aws:iam::aws:policy/ReadOnlyAccess"}}
	req := httptest.NewRequest(http.MethodPost, "/users/alice/attach", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://"+req.Host)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusSeeOther, rec.Code)

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/users/alice", nil))
	assert.Contains(t, rec.Body.String(), "ReadOnlyAccess")
}

// openUI serves the UI without sign-in (auth.enabled: false) so tests can
// exercise the pages directly; sign-in is covered in pkgs/v1/server/ui.
func openUI[T interface {
	SetAuth(sharedui.Auth) *sharedui.Server
}](s T) T {
	s.SetAuth(sharedui.Auth{Open: true})
	return s
}
