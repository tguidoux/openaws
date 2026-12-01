package tests

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/codedeploy/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

func newUIServer(t *testing.T) *ui.Server {
	t.Helper()
	engine, err := codedeploy.New(memory.New(), codedeploy.Options{Region: "us-east-1", AccountID: "123456789012"})
	require.NoError(t, err)
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	return openUI(ui.NewServer(0, engine, credentials.NewMemoryCredentialStore(), "http://localhost:9390",
		"us-east-1", "123456789012", true, log))
}

func TestPagesRender(t *testing.T) {
	srv := newUIServer(t)
	for path, want := range map[string]string{
		"/":            "Applications",
		"/configs":     "Deployment configurations",
		"/credentials": "Credentials",
		"/metrics":     "Metrics",
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), want, path)
	}
}

func TestAppPageRenders(t *testing.T) {
	srv := newUIServer(t)
	// The engine behind this server is empty; the app page renders the error
	// template for a missing application.
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/apps/nope", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "Application not found")
}

// openUI serves the UI without sign-in (auth.enabled: false) so tests can
// exercise the pages directly; sign-in is covered in pkgs/v1/server/ui.
func openUI[T interface {
	SetAuth(sharedui.Auth) *sharedui.Server
}](s T) T {
	s.SetAuth(sharedui.Auth{Open: true})
	return s
}
