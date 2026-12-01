package ui

import (
	"net/http"
	"strings"
)

// notFoundPage is served instead of Go's plain-text "404 page not found",
// so a mistyped or stale URL still shows a way back. It is self-contained
// (the service identity is unknown here) and uses the shared stylesheet.
const notFoundPage = `<!DOCTYPE html>
<html lang="en" data-theme="dark">
<head>
<meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>Page not found</title>
<link rel="stylesheet" href="/static/style.css">
<script src="/static/theme.js"></script>
</head>
<body>
<main class="container" id="main" style="margin:0 auto;max-width:640px;padding-top:12vh">
<h1>Page not found</h1>
<p class="muted" style="margin-bottom:20px">This page doesn't exist or has moved. Check the address, or start again from the service home.</p>
<a class="btn btn-primary" href="/">Go to the service home</a>
</main>
</body>
</html>
`

// WithNotFoundPage replaces plain-text 404 responses to browser GET requests
// with an HTML page that links back to the service home. JSON and API
// responses (anything not text/plain) pass through untouched.
func WithNotFoundPage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Accept"), "text/html") {
			next.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(&notFoundWriter{ResponseWriter: w}, r)
	})
}

// notFoundWriter swallows a plain-text 404 body and writes the HTML page.
type notFoundWriter struct {
	http.ResponseWriter
	replaced bool
	wrote    bool
}

func (n *notFoundWriter) WriteHeader(code int) {
	if n.wrote {
		return
	}
	n.wrote = true
	if code == http.StatusNotFound && strings.HasPrefix(n.Header().Get("Content-Type"), "text/plain") {
		n.replaced = true
		n.Header().Set("Content-Type", "text/html; charset=utf-8")
		n.Header().Del("Content-Length")
		n.ResponseWriter.WriteHeader(code)
		_, _ = n.ResponseWriter.Write([]byte(notFoundPage))
		return
	}
	n.ResponseWriter.WriteHeader(code)
}

func (n *notFoundWriter) Write(b []byte) (int, error) {
	if !n.wrote {
		n.WriteHeader(http.StatusOK)
	}
	if n.replaced {
		return len(b), nil
	}
	return n.ResponseWriter.Write(b)
}

func (n *notFoundWriter) Flush() {
	if f, ok := n.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
