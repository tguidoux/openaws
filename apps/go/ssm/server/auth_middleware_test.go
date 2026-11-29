package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

func newTestAuth() http.Handler {
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return newAuthMiddleware(credentials.NewMemoryCredentialStore(), "us-east-1", nil, log)(ok)
}

func TestAuthErrorsUseAWSJSON11(t *testing.T) {
	rr := httptest.NewRecorder()
	newTestAuth().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/", nil))

	assert.Equal(t, http.StatusBadRequest, rr.Code)
	assert.Equal(t, "application/x-amz-json-1.1", rr.Header().Get("Content-Type"))
	assert.Equal(t, "MissingAuthenticationTokenException", rr.Header().Get("X-Amzn-ErrorType"))
	assert.Contains(t, rr.Body.String(), `"__type":"MissingAuthenticationTokenException"`)
}

func TestAuthSkipsAgentAndDataChannelPaths(t *testing.T) {
	h := newTestAuth()
	for _, path := range []string{"/agent/v1/poll", "/v1/data-channel/sess-1"} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest(http.MethodPost, path, nil))
		assert.Equal(t, http.StatusOK, rr.Code, path)
		assert.True(t, IsExemptPath(path), path)
	}
	assert.False(t, IsExemptPath("/"))
}
