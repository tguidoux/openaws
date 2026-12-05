package ui

import (
	"crypto/tls"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/server/serverbase"
)

func fsSub(f embed.FS, dir string) (embed.FS, error) {
	// embed.FS already implements fs.FS; fs.Sub returns an fs.FS which we
	// bridge back for the embed-typed return used by StaticFS.
	sub, err := fs.Sub(f, dir)
	if err != nil {
		return embed.FS{}, err
	}
	efs, ok := sub.(embed.FS)
	if !ok {
		// fs.Sub returns a composite; serve through it via a wrapper that
		// embeds the original and restricts the tree.
		return f, nil
	}
	return efs, nil
}

func mustRead(f embed.FS, name string) string {
	b, err := f.ReadFile(name)
	if err != nil {
		panic(fmt.Sprintf("failed to read %s: %v", name, err))
	}
	return string(b)
}

func pathEscape(s string) string { return url.PathEscape(s) }

func queryEscape(s string) string { return url.QueryEscape(s) }

func fmtGoTime(t time.Time) string {
	return t.Local().Format("2006-01-02 15:04:05")
}

func jsonEncode(w io.Writer, v any) error {
	return jsonMarshal(w, v)
}

// Server is the shared web UI HTTP server. It serves the embedded static
// assets and wraps the mux with security headers, CSRF protection and the
// sign-in gate; services construct it with their own mux of pages.
type Server struct {
	*serverbase.Server
	gate   *loginGate
	llmDoc atomic.Pointer[http.Handler]
	public atomic.Pointer[publicRoute]
}

// publicRoute is a path prefix served without sign-in (SetPublic).
type publicRoute struct {
	prefix  string
	handler http.Handler
}

// NewServer creates a UI server on the given port with the service's route
// mux. The shared static assets are mounted at /static/; the mux is wrapped
// with security headers, CSRF protection and a sign-in gate. If tlsCfg is
// non-nil, the server uses HTTPS.
//
// The UI denies every request until SetAuth configures who may use it: the
// pages give full access to the service's data and credentials.
func NewServer(port int, mux *http.ServeMux, tlsCfg *tls.Config) *Server {
	mux.Handle("/static/", StaticHandler())

	s := &Server{gate: newLoginGate(WithNotFoundPage(mux))}
	securedMux := WithCSRFProtection(WithSecurityHeaders(s.gate))
	// The LLM documentation is public: it is served before the sign-in gate.
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if doc := s.llmDoc.Load(); doc != nil && serverbase.IsLLMDocPath(r.URL.Path) {
			(*doc).ServeHTTP(w, r)
			return
		}
		if pub := s.public.Load(); pub != nil && strings.HasPrefix(r.URL.Path, pub.prefix) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			WithSecurityHeaders(pub.handler).ServeHTTP(w, r)
			return
		}
		securedMux.ServeHTTP(w, r)
	})
	s.Server = serverbase.New(port, handler, tlsCfg, 10*time.Second, 10*time.Second, 120*time.Second)
	return s
}

// SetLLMDoc serves doc, the service's embedded llm.txt, at /llm.txt and
// /llms.txt without sign-in. It returns the server for chaining.
func (s *Server) SetLLMDoc(doc []byte) *Server {
	h := serverbase.LLMDocHandler(doc)
	s.llmDoc.Store(&h)
	return s
}

// SetPublic serves GET requests under prefix (e.g. "/shared/") with h,
// without sign-in, for pages that authenticate themselves (tokenised
// read-only share links). Only GET and HEAD are accepted. It returns the
// server for chaining.
func (s *Server) SetPublic(prefix string, h http.Handler) *Server {
	s.public.Store(&publicRoute{prefix: prefix, handler: h})
	return s
}

// SetAuth configures the sign-in required by the UI (see Auth and
// ServiceAuth). It returns the server for chaining.
func (s *Server) SetAuth(a Auth) *Server {
	s.gate.auth.Store(&a)
	return s
}

// StaticHandler serves the shared static assets (style.css, app.js) for a
// mux mounted at /static/.
func StaticHandler() http.Handler {
	staticSub, err := fs.Sub(assetsFS, "static")
	if err != nil {
		panic(fmt.Sprintf("failed to create static sub-filesystem: %v", err))
	}
	return http.StripPrefix("/static/", http.FileServer(http.FS(staticSub)))
}

// WithSecurityHeaders wraps an http.Handler with standard security headers.
func WithSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:;")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		// HSTS only makes sense over HTTPS — only set it when the request
		// is already over TLS (directly or via a TLS-terminating proxy).
		if r.TLS != nil {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

// WithCSRFProtection rejects cross-origin POST/PUT/DELETE/PATCH requests
// by validating the Origin header against the request host.
// This is a lightweight CSRF defense that does not require session state.
// Same-origin browsers always send an Origin or Referer header on cross-site
// form submissions; if neither is present, the request is allowed only for
// safe methods (GET, HEAD, OPTIONS).
func WithCSRFProtection(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only check state-changing methods
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}

		origin := r.Header.Get("Origin")
		if origin == "" {
			// Fall back to Referer header
			referer := r.Header.Get("Referer")
			if referer == "" {
				// No Origin or Referer — reject for safety
				http.Error(w, "Forbidden: missing Origin header", http.StatusForbidden)
				return
			}
			origin = referer
		}

		// Parse the origin to extract the host
		// Origin can be "https://host:port" or "host:port"
		originHost := origin
		if strings.HasPrefix(origin, "http://") {
			originHost = strings.TrimPrefix(origin, "http://")
		} else if strings.HasPrefix(origin, "https://") {
			originHost = strings.TrimPrefix(origin, "https://")
		}
		// Strip path from Referer
		if idx := strings.Index(originHost, "/"); idx >= 0 {
			originHost = originHost[:idx]
		}

		requestHost := r.Host
		if originHost != requestHost {
			http.Error(w, "Forbidden: cross-origin request rejected", http.StatusForbidden)
			return
		}

		next.ServeHTTP(w, r)
	})
}
