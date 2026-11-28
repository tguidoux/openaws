package tests

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tguidoux/openaws/apps/go/tickets/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

func TestPagesRender(t *testing.T) {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	srv := ui.NewServer(0, credentials.NewMemoryCredentialStore(), "http://localhost:9340", "us-east-1", "123456789012", true, log)
	for path, want := range map[string]string{"/": "OpenTickets", "/credentials": "Credentials", "/metrics": "Metrics"} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), want, path)
	}
}
