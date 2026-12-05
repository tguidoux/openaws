package ui

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

// DefaultSessionTTL is how long a UI sign-in lasts.
const DefaultSessionTTL = 8 * time.Hour

// ConsolePrincipal is the principal of requests proxied by the openaws
// console, which authenticate with the shared openaws token.
const ConsolePrincipal = "openaws-console"

// ErrInvalidLogin is returned by an Authenticator for unknown access keys or
// wrong secrets.
var ErrInvalidLogin = errors.New("invalid access key ID or secret access key")

// Principal is who signed in to a UI.
type Principal struct {
	// Name identifies the principal in logs (ARN, access key ID, ...).
	Name string
	// Root is true for the account root user and the openaws console token:
	// principals allowed to manage root access keys.
	Root bool
	// Identity is the OpenIAM identity of principals signed in with OpenIAM
	// access keys (nil otherwise), so pages can authorize single actions
	// (iamauth.Enforcement.AuthorizeUI).
	Identity *iampolicy.Identity
	// SessionToken is the STS session token of principals signed in with
	// temporary credentials (kept server-side, never sent to the browser),
	// so pages can resolve the identity again.
	SessionToken string
}

// SessionTokenField is the optional sign-in form field carrying the session
// token of temporary credentials (STS AssumeRole, AssumeRoleWithWebIdentity).
const SessionTokenField = "sessionToken"

// SessionToken returns the session token entered on the sign-in form of r
// ("" for long-term access keys or when r is nil).
func SessionToken(r *http.Request) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.PostFormValue(SessionTokenField))
}

// Authenticator checks the access key and secret entered on the UI sign-in
// page (and the session token of temporary credentials, see SessionToken)
// and returns the principal. It returns an error when the key is
// unknown, the secret is wrong or the principal may not use the UI.
type Authenticator func(ctx context.Context, r *http.Request, accessKeyID, secret string) (Principal, error)

// CredentialStoreAuthenticator signs in with the access keys of a service's
// local credential store (the keys its API accepts without OpenIAM).
func CredentialStoreAuthenticator(store credentials.CredentialStore) Authenticator {
	return func(_ context.Context, r *http.Request, accessKeyID, secret string) (Principal, error) {
		if store == nil {
			return Principal{}, ErrInvalidLogin
		}
		c, err := store.GetByAccessKeyID(accessKeyID)
		// Local keys are long-term: a session token belongs to other credentials.
		if err != nil || c == nil || SessionToken(r) != "" || subtle.ConstantTimeCompare([]byte(c.SecretAccessKey), []byte(secret)) != 1 {
			return Principal{}, ErrInvalidLogin
		}
		name := c.AccessKeyID
		if c.Label != "" {
			name += " (" + c.Label + ")"
		}
		// Keys of the local store are allowed everything on the service.
		return Principal{Name: name, Root: true}, nil
	}
}

// Auth configures who may use a service web UI. The UI gives full access to
// the service's data, so every page requires a sign-in unless Open is set.
type Auth struct {
	// Service is the service name ("sqs"); it names the session cookie.
	Service string
	// Title is the display name shown on the sign-in page ("OpenSQS").
	Title string
	// Open serves the UI without sign-in. Only for auth.enabled: false,
	// where the API is unauthenticated too.
	Open bool
	// Authenticate checks the access keys entered on the sign-in page. Nil
	// disables the sign-in form.
	Authenticate Authenticator
	// Tokens are the shared openaws tokens (openaws.token and
	// openaws.console.token). Requests carrying one as
	// "Authorization: Bearer <token>" are authenticated: the openaws console
	// sends it when it proxies the UI behind its own login. Empty values are
	// ignored.
	Tokens []string
	// AllowedHosts, when non-empty, restricts the Host header of every
	// request (ui.allowedHosts) to these names, with or without a port
	// ("sqs", "sqs:9325", "localhost"). A leading "*." matches subdomains.
	// It defeats DNS rebinding, which reuses a browser on the network to
	// reach the UI through an attacker's domain name.
	AllowedHosts []string
	// IAMManaged reports that OpenIAM authenticates the service's API (the
	// shared openaws.iam.url): access keys live in OpenIAM and the service's
	// own credential store is not used. The UI then explains it on the
	// sign-in and Credentials pages instead of offering to create keys there.
	IAMManaged bool
	// SessionTTL is the sign-in lifetime (default DefaultSessionTTL).
	SessionTTL time.Duration
	// Log records sign-ins and failures.
	Log logger.LoggerInterface
}

type principalKey struct{}

type iamManagedKey struct{}

// IAMManagedFromContext reports whether the UI request is served by a
// service whose access keys are managed by OpenIAM (Auth.IAMManaged).
func IAMManagedFromContext(ctx context.Context) bool {
	v, _ := ctx.Value(iamManagedKey{}).(bool)
	return v
}

// WithIAMManaged returns ctx marking the service as managed by OpenIAM.
func WithIAMManaged(ctx context.Context, managed bool) context.Context {
	return context.WithValue(ctx, iamManagedKey{}, managed)
}

// PrincipalFromContext returns the signed-in principal of a UI request
// (false when the UI is open).
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// WithPrincipal returns ctx carrying the signed-in UI principal.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

type session struct {
	principal Principal
	expires   time.Time
}

// loginGate requires a sign-in on every UI route except the sign-in page and
// the static assets. Without SetAuth it denies everything (fail closed).
type loginGate struct {
	next     http.Handler
	auth     atomic.Pointer[Auth]
	mu       sync.Mutex
	sessions map[string]session
	page     *template.Template
}

func newLoginGate(next http.Handler) *loginGate {
	return &loginGate{
		next:     next,
		sessions: map[string]session{},
		page:     ParsePages(map[string]string{"login.html": mustRead(assetsFS, "templates/login.html")}, nil)["login.html"],
	}
}

func (g *loginGate) cookieName(a *Auth) string {
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, a.Service)
	return "openaws_ui_" + name
}

func (g *loginGate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a := g.auth.Load()
	if a == nil {
		http.Error(w, "UI authentication is not configured", http.StatusServiceUnavailable)
		return
	}
	if !hostAllowed(r.Host, a.AllowedHosts) {
		g.logf(a, true, "UI request rejected: host %q is not in ui.allowedHosts (from %s)", r.Host, r.RemoteAddr)
		http.Error(w, "Misdirected request: host not allowed", http.StatusMisdirectedRequest)
		return
	}
	r = r.WithContext(WithIAMManaged(r.Context(), a.IAMManaged))
	if a.Open || strings.HasPrefix(r.URL.Path, "/static/") {
		g.next.ServeHTTP(w, r)
		return
	}
	switch r.URL.Path {
	case "/login":
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			g.renderLogin(w, r, a, http.StatusOK, r.URL.Query().Get("error"))
		case http.MethodPost:
			g.login(w, r, a)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
		return
	case "/logout":
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		g.logout(w, r, a)
		return
	}
	principal, ok, badToken := g.authenticated(r, a)
	if badToken {
		g.logf(a, true, "UI request with an invalid openaws token from %s: the console's openaws.token does not match this service", r.RemoteAddr)
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			g.renderLogin(w, r, a, http.StatusUnauthorized, tokenMismatchMessage)
			return
		}
		http.Error(w, tokenMismatchMessage, http.StatusUnauthorized)
		return
	}
	if !ok {
		if IsPartialRequest(r) {
			// The Refresh control shows "Session expired" instead of
			// swapping the sign-in form into the panel.
			http.Error(w, "sign-in required", http.StatusUnauthorized)
			return
		}
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && !strings.HasPrefix(r.URL.Path, "/api/") {
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		http.Error(w, "sign-in required", http.StatusUnauthorized)
		return
	}
	g.next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), principal)))
}

// tokenMismatchMessage explains a console proxy request whose token this
// service does not accept.
const tokenMismatchMessage = "The openaws console could not sign in to this UI: its openaws.token does not match this service's openaws.token. Set the same token on the console and the service, or sign in with an access key."

// authenticated checks the openaws token (console proxy) or the session
// cookie. badToken reports a bearer token that matches no configured token.
func (g *loginGate) authenticated(r *http.Request, a *Auth) (p Principal, ok, badToken bool) {
	if token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); found {
		for _, want := range a.Tokens {
			if want != "" && subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1 {
				return Principal{Name: ConsolePrincipal, Root: true}, true, false
			}
		}
		return Principal{}, false, true
	}
	c, err := r.Cookie(g.cookieName(a))
	if err != nil || c.Value == "" {
		return Principal{}, false, false
	}
	key := hashToken(c.Value)
	g.mu.Lock()
	defer g.mu.Unlock()
	s, found := g.sessions[key]
	if !found {
		return Principal{}, false, false
	}
	if time.Now().After(s.expires) {
		delete(g.sessions, key)
		return Principal{}, false, false
	}
	return s.principal, true, false
}

// hostAllowed checks a Host header against ui.allowedHosts (empty allows
// every host). Entries without a port match any port.
func hostAllowed(host string, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	name = strings.Trim(name, "[]")
	for _, a := range allowed {
		a = strings.ToLower(strings.TrimSpace(a))
		switch {
		case a == "":
		case a == host || a == name:
			return true
		case strings.HasPrefix(a, "*.") && strings.HasSuffix(name, a[1:]):
			return true
		}
	}
	return false
}

func (g *loginGate) login(w http.ResponseWriter, r *http.Request, a *Auth) {
	if err := r.ParseForm(); err != nil {
		g.renderLogin(w, r, a, http.StatusBadRequest, "Invalid form data")
		return
	}
	accessKeyID := strings.TrimSpace(r.PostFormValue("accessKeyId"))
	secret := strings.TrimSpace(r.PostFormValue("secretAccessKey"))
	if a.Authenticate == nil {
		g.renderLogin(w, r, a, http.StatusForbidden, "Sign-in with access keys is not available; open this UI through the openaws console.")
		return
	}
	if accessKeyID == "" || secret == "" {
		g.renderLogin(w, r, a, http.StatusUnauthorized, "Enter an access key ID and a secret access key.")
		return
	}
	principal, err := a.Authenticate(r.Context(), r, accessKeyID, secret)
	if err != nil {
		g.logf(a, true, "UI sign-in failed for access key %s from %s: %v", accessKeyID, r.RemoteAddr, err)
		msg := "Invalid access key ID or secret access key."
		if !errors.Is(err, ErrInvalidLogin) {
			msg = "Sign-in denied: " + err.Error()
		}
		g.renderLogin(w, r, a, http.StatusUnauthorized, msg)
		return
	}
	token, err := newSessionToken()
	if err != nil {
		http.Error(w, "failed to create session", http.StatusInternalServerError)
		return
	}
	ttl := a.SessionTTL
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	now := time.Now()
	// A sign-in with temporary credentials ends when they expire.
	if id := principal.Identity; id != nil && id.Expiration != nil && id.Expiration.Before(now.Add(ttl)) {
		ttl = id.Expiration.Sub(now)
		if ttl <= 0 {
			g.renderLogin(w, r, a, http.StatusUnauthorized, "These temporary credentials have expired.")
			return
		}
	}
	g.mu.Lock()
	for k, s := range g.sessions {
		if now.After(s.expires) {
			delete(g.sessions, k)
		}
	}
	g.sessions[hashToken(token)] = session{principal: principal, expires: now.Add(ttl)}
	g.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name: g.cookieName(a), Value: token, Path: "/", HttpOnly: true,
		Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode, MaxAge: int(ttl.Seconds()),
	})
	g.logf(a, false, "UI sign-in of %s from %s", principal.Name, r.RemoteAddr)
	http.Redirect(w, r, safeNext(r.PostFormValue("next")), http.StatusSeeOther)
}

func (g *loginGate) logout(w http.ResponseWriter, r *http.Request, a *Auth) {
	if c, err := r.Cookie(g.cookieName(a)); err == nil {
		g.mu.Lock()
		delete(g.sessions, hashToken(c.Value))
		g.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: g.cookieName(a), Value: "", Path: "/", HttpOnly: true, MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

type loginPage struct {
	*Page
	Next       string
	Available  bool
	IAMManaged bool
}

func (g *loginGate) renderLogin(w http.ResponseWriter, r *http.Request, a *Auth, status int, errMsg string) {
	title := a.Title
	if title == "" {
		title = a.Service
	}
	next := r.URL.Query().Get("next")
	if r.Method == http.MethodPost {
		next = r.PostFormValue("next")
	}
	data := loginPage{
		Page: &Page{Base: Base{ServiceName: title, HideBuiltinLinks: true}, Title: "Sign in", Error: errMsg},
		Next: safeNext(next), Available: a.Authenticate != nil, IAMManaged: a.IAMManaged,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = g.page.ExecuteTemplate(w, "layout", data)
}

func (g *loginGate) logf(a *Auth, warn bool, format string, args ...any) {
	if a.Log == nil {
		return
	}
	if warn {
		a.Log.Warningf(format, args...)
		return
	}
	a.Log.Infof(format, args...)
}

// safeNext keeps post-sign-in redirects on this UI (no open redirect).
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") ||
		strings.HasPrefix(next, "/login") || strings.HasPrefix(next, "/logout") {
		return "/"
	}
	return next
}

func newSessionToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
