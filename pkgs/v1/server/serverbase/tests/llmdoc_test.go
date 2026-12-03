package tests

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tguidoux/openaws/pkgs/v1/server/serverbase"
)

const doc = "# OpenTest\n\n> LLM documentation.\n"

func apiHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("api"))
	})
}

func serve(h http.Handler, method, path string, mutate func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if mutate != nil {
		mutate(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestWithLLMDoc_ServesBothPathsWithoutAuth(t *testing.T) {
	h := serverbase.WithLLMDoc([]byte(doc), apiHandler())
	for _, path := range []string{"/llm.txt", "/llms.txt"} {
		rec := serve(h, http.MethodGet, path, nil)
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Equal(t, doc, rec.Body.String(), path)
		assert.Equal(t, "text/plain; charset=utf-8", rec.Header().Get("Content-Type"))
		assert.NotEmpty(t, rec.Header().Get("ETag"))
	}
}

func TestWithLLMDoc_HeadAndConditionalGet(t *testing.T) {
	h := serverbase.WithLLMDoc([]byte(doc), apiHandler())
	head := serve(h, http.MethodHead, "/llm.txt", nil)
	assert.Equal(t, http.StatusOK, head.Code)
	assert.Empty(t, head.Body.String())

	etag := head.Header().Get("ETag")
	rec := serve(h, http.MethodGet, "/llm.txt", func(r *http.Request) { r.Header.Set("If-None-Match", etag) })
	assert.Equal(t, http.StatusNotModified, rec.Code)
}

func TestWithLLMDoc_PassesOtherRequestsToTheAPI(t *testing.T) {
	h := serverbase.WithLLMDoc([]byte(doc), apiHandler())
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/"},
		{http.MethodGet, "/llm.txt/key"},
		{http.MethodPost, "/llm.txt"},
		{http.MethodPut, "/llms.txt"},
	} {
		rec := serve(h, tc.method, tc.path, nil)
		assert.Equal(t, "api", rec.Body.String(), "%s %s", tc.method, tc.path)
	}
}

func TestWithLLMDoc_SkipKeepsRequestForTheAPI(t *testing.T) {
	signed := func(r *http.Request) bool { return r.Header.Get("Authorization") != "" }
	h := serverbase.WithLLMDoc([]byte(doc), apiHandler(), signed)
	assert.Equal(t, doc, serve(h, http.MethodGet, "/llm.txt", nil).Body.String())
	rec := serve(h, http.MethodGet, "/llm.txt", func(r *http.Request) { r.Header.Set("Authorization", "AWS4-HMAC-SHA256 ...") })
	assert.Equal(t, "api", rec.Body.String())
}

func TestLLMDocHandler_RejectsWrites(t *testing.T) {
	rec := serve(serverbase.LLMDocHandler([]byte(doc)), http.MethodPost, "/llm.txt", nil)
	assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	assert.Equal(t, "GET, HEAD", rec.Header().Get("Allow"))
}
