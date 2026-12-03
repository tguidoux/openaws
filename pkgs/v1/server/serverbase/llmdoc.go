package serverbase

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"time"
)

// LLMDocPaths are the paths serving a service's LLM-oriented documentation
// (the llms.txt convention; /llm.txt is the openaws name, /llms.txt an alias).
var LLMDocPaths = []string{"/llm.txt", "/llms.txt"}

// IsLLMDocPath reports whether path serves the LLM documentation.
func IsLLMDocPath(path string) bool {
	for _, p := range LLMDocPaths {
		if path == p {
			return true
		}
	}
	return false
}

// LLMDocHandler serves doc, a service's embedded llm.txt, as public plain
// text: GET and HEAD only, with an ETag for conditional requests.
func LLMDocHandler(doc []byte) http.Handler {
	sum := sha256.Sum256(doc)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "public, max-age=300")
		h.Set("ETag", etag)
		http.ServeContent(w, r, "llm.txt", time.Time{}, bytes.NewReader(doc))
	})
}

// WithLLMDoc serves doc on GET and HEAD requests for LLMDocPaths and passes
// every other request to next. Wrap it outermost (around authentication and
// rate limiting): the file is public documentation. skip, when set, keeps a
// request for the service's own API (S3, where "/llm.txt" can be a bucket).
func WithLLMDoc(doc []byte, next http.Handler, skip ...func(*http.Request) bool) http.Handler {
	docHandler := LLMDocHandler(doc)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !IsLLMDocPath(r.URL.Path) || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
			next.ServeHTTP(w, r)
			return
		}
		for _, s := range skip {
			if s != nil && s(r) {
				next.ServeHTTP(w, r)
				return
			}
		}
		docHandler.ServeHTTP(w, r)
	})
}
