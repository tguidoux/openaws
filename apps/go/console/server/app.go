package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

//go:embed templates/*.html
var templateFS embed.FS

// sessionCookie holds the console login session.
const sessionCookie = "openaws_console"

// app is the openaws console.
type app struct {
	cfg      ServerConfig
	log      logger.LoggerInterface
	registry *registry
	state    *stateStore
	pages    map[string]*template.Template
	admin    func(apiURL string) *admin.Client

	proxyMu sync.Mutex
	proxies map[string]proxyEntry
}

type proxyEntry struct {
	uiURL   string
	handler http.Handler
}

func newApp(cfg ServerConfig, state *stateStore, log logger.LoggerInterface) *app {
	a := &app{
		cfg:      cfg,
		log:      log,
		registry: newRegistry(cfg.Console.ServiceTTL()),
		state:    state,
		proxies:  map[string]proxyEntry{},
		admin:    func(apiURL string) *admin.Client { return admin.NewClient(apiURL, cfg.OpenAWS.Token) },
	}
	for _, s := range cfg.Console.Services {
		a.registry.upsert(s, true)
	}
	a.pages = parsePages()
	return a
}

func parsePages() map[string]*template.Template {
	names, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		panic(err)
	}
	partials, err := templateFS.ReadFile("templates/_partials.html")
	if err != nil {
		panic(err)
	}
	sources := map[string]string{}
	for _, n := range names {
		name := strings.TrimPrefix(n, "templates/")
		if strings.HasPrefix(name, "_") {
			continue
		}
		b, err := templateFS.ReadFile(n)
		if err != nil {
			panic(err)
		}
		// Every page can use the shared partials ({{template "created" .}}).
		sources[name] = string(partials) + string(b)
	}
	return sharedui.ParsePages(sources, nil)
}

// routes builds the console handler.
func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	// Machine endpoints (bearer-token auth).
	mux.HandleFunc("POST "+console.RegisterPath, a.handleRegister)
	mux.HandleFunc("GET /api/v1/services", a.requireToken(a.handleAPIServices))
	mux.HandleFunc("POST /api/v1/onboarding", a.requireToken(a.handleAPIOnboarding))

	// Browser endpoints.
	mux.HandleFunc("GET /{$}", a.page(a.handleHome))
	mux.HandleFunc("GET /onboarding", a.handleOnboardingForm)
	mux.HandleFunc("POST /onboarding", a.handleOnboardingSubmit)
	mux.HandleFunc("GET /login", a.handleLoginForm)
	mux.HandleFunc("POST /login", a.handleLogin)
	mux.HandleFunc("POST /logout", a.handleLogout)
	mux.HandleFunc("GET /access-keys", a.page(a.handleAccessKeys))
	mux.HandleFunc("POST /access-keys", a.page(a.handleCreateAccessKey))
	mux.HandleFunc("GET /settings", a.page(a.handleSettings))
	mux.HandleFunc("POST /settings", a.page(a.handleSaveSettings))
	mux.Handle(servicePrefix, a.page(a.handleService))
	mux.Handle("GET /static/", sharedui.StaticHandler())

	return sharedui.WithSecurityHeaders(withCSRF(mux))
}

// ---------------------------------------------------------------------------
// Access control
// ---------------------------------------------------------------------------

func (a *app) tokenOK(r *http.Request) bool {
	want := a.cfg.OpenAWS.Token
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return want != "" && ok && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (a *app) requireToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.tokenOK(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing or invalid openaws token"})
			return
		}
		next(w, r)
	}
}

// needsPassword reports whether login is enabled but no password was set
// (onboarding ran while login was disabled).
func (a *app) needsPassword() bool {
	return a.cfg.Console.LoginEnabled() && a.state.snapshot().Onboarded && !a.state.hasPassword()
}

// page gates browser pages: onboarding first, then login (when enabled).
func (a *app) page(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st := a.state.snapshot()
		if !st.Onboarded || a.needsPassword() {
			http.Redirect(w, r, "/onboarding", http.StatusSeeOther)
			return
		}
		if a.cfg.Console.LoginEnabled() && !a.loggedIn(r) {
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

func (a *app) loggedIn(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	return err == nil && a.state.validSession(c.Value)
}

func (a *app) startSession(w http.ResponseWriter, r *http.Request) error {
	token, err := a.state.newSession()
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/", HttpOnly: true,
		Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode, MaxAge: int(a.state.ttl.Seconds()),
	})
	return nil
}

// withCSRF rejects cross-origin state-changing browser requests. Machine
// endpoints under /api/v1/ authenticate with a bearer token instead.
func withCSRF(next http.Handler) http.Handler {
	csrf := sharedui.WithCSRFProtection(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/") {
			next.ServeHTTP(w, r)
			return
		}
		csrf.ServeHTTP(w, r)
	})
}

// ---------------------------------------------------------------------------
// Registration
// ---------------------------------------------------------------------------

func (a *app) handleRegister(w http.ResponseWriter, r *http.Request) {
	if !a.tokenOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing or invalid openaws token"})
		return
	}
	var reg console.Registration
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&reg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid registration"})
		return
	}
	if err := reg.Validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if _, known := a.registry.get(reg.Name); !known {
		a.log.Infof("service %q registered (api=%s ui=%s)", reg.Name, reg.APIURL, reg.UIURL)
	}
	a.registry.upsert(reg, false)
	w.WriteHeader(http.StatusNoContent)
}

// serviceView is the JSON/template view of a registered service.
type serviceView struct {
	Name        string    `json:"name"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Endpoint    string    `json:"endpoint"`
	HasUI       bool      `json:"hasUi"`
	AdminAPI    bool      `json:"adminApi"`
	Region      string    `json:"region,omitempty"`
	LastSeen    time.Time `json:"lastSeen"`
	Static      bool      `json:"static"`
	// apiURL is the internal URL used for admin API calls (not exposed).
	apiURL string
}

func (a *app) views() []serviceView {
	var out []serviceView
	for _, s := range a.registry.list() {
		title := s.Title
		if title == "" {
			title = s.Name
		}
		out = append(out, serviceView{
			Name: s.Name, Title: title, Description: s.Description, Endpoint: firstNonEmpty(s.PublicURL, s.APIURL), apiURL: s.APIURL,
			HasUI: s.UIURL != "", AdminAPI: s.AdminAPI, Region: s.Region, LastSeen: s.LastSeen, Static: s.Static,
		})
	}
	return out
}

func (a *app) handleAPIServices(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, a.views())
}

// ---------------------------------------------------------------------------
// Pages
// ---------------------------------------------------------------------------

// pageData is passed to every console template.
type pageData struct {
	sharedui.Page
	Services []serviceView
	Settings settings
	Login    bool
	Next     string
	Form     map[string]string
	Results  []syncResult
	Keys     []serviceKeys
	Created  *admin.Credential
}

func (a *app) newPage(r *http.Request, title, nav string) *pageData {
	st := a.state.snapshot()
	name := st.Settings.DisplayName
	if name == "" {
		name = "openaws"
	}
	// Before onboarding/login, show no navigation.
	if !st.Onboarded || (a.cfg.Console.LoginEnabled() && !a.loggedIn(r)) {
		return &pageData{
			Page: sharedui.Page{
				Base:  sharedui.Base{ServiceName: name, HideBuiltinLinks: true},
				Title: title, Nav: nav,
				Error: r.URL.Query().Get("error"), Success: r.URL.Query().Get("success"),
			},
			Services: a.views(), Settings: st.Settings, Login: a.cfg.Console.LoginEnabled(),
		}
	}
	links := []sharedui.NavLink{{Key: "home", Href: "/", Text: "Services"}}
	for _, s := range a.views() {
		if s.HasUI {
			links = append(links, sharedui.NavLink{Key: "svc:" + s.Name, Href: servicePrefix + s.Name + "/", Text: s.Title})
		}
	}
	links = append(links,
		sharedui.NavLink{Key: "keys", Href: "/access-keys", Text: "Access keys"},
		sharedui.NavLink{Key: "settings", Href: "/settings", Text: "Settings"})
	return &pageData{
		Page: sharedui.Page{
			Base:    sharedui.Base{ServiceName: name, NavLinks: links, HideBuiltinLinks: true},
			Title:   title,
			Nav:     nav,
			Error:   r.URL.Query().Get("error"),
			Success: r.URL.Query().Get("success"),
		},
		Services: a.views(),
		Settings: st.Settings,
		Login:    a.cfg.Console.LoginEnabled(),
	}
}

func (a *app) render(w http.ResponseWriter, name string, d *pageData) {
	t, ok := a.pages[name]
	if !ok {
		http.Error(w, "template not found", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, "layout", d); err != nil {
		a.log.Errorf("rendering %s: %v", name, err)
	}
}

func (a *app) handleHome(w http.ResponseWriter, r *http.Request) {
	a.render(w, "home.html", a.newPage(r, "Services", "home"))
}

// handleService proxies /services/<name>/... to the service UI.
func (a *app) handleService(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, servicePrefix)
	name, _, _ := strings.Cut(rest, "/")
	svc, ok := a.registry.get(name)
	if !ok || svc.UIURL == "" {
		http.Redirect(w, r, "/?error="+url.QueryEscape("Service "+name+" is not registered or has no UI"), http.StatusSeeOther)
		return
	}
	if rest == name {
		http.Redirect(w, r, servicePrefix+name+"/", http.StatusMovedPermanently)
		return
	}
	h, err := a.proxyFor(svc)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	h.ServeHTTP(w, r)
}

func (a *app) proxyFor(svc registered) (http.Handler, error) {
	a.proxyMu.Lock()
	defer a.proxyMu.Unlock()
	if p, ok := a.proxies[svc.Name]; ok && p.uiURL == svc.UIURL {
		return p.handler, nil
	}
	target, err := url.Parse(svc.UIURL)
	if err != nil {
		return nil, err
	}
	h := newServiceProxy(svc.Name, target, func(r *http.Request) string { return a.consoleBar(r, svc.Name) })
	a.proxies[svc.Name] = proxyEntry{uiURL: svc.UIURL, handler: h}
	return h, nil
}

// consoleBar is the strip injected at the top of every proxied service page.
func (a *app) consoleBar(_ *http.Request, current string) string {
	st := a.state.snapshot()
	name := st.Settings.DisplayName
	if name == "" {
		name = "openaws"
	}
	var b strings.Builder
	b.WriteString(`<div class="openaws-console-bar"><a class="openaws-console-home" href="/">` + template.HTMLEscapeString(name) + `</a>`)
	for _, s := range a.views() {
		if !s.HasUI {
			continue
		}
		cls := ""
		if s.Name == current {
			cls = ` class="active"`
		}
		b.WriteString(`<a` + cls + ` href="` + servicePrefix + template.HTMLEscapeString(s.Name) + `/">` + template.HTMLEscapeString(s.Title) + `</a>`)
	}
	b.WriteString(`<a href="/access-keys">Access keys</a></div>`)
	// Uses the shared theme tokens so the bar follows the service UI's light/dark theme.
	b.WriteString(`<style>.openaws-console-bar{display:flex;gap:1rem;align-items:center;padding:.4rem 1.25rem;background:var(--bg,#141422);border-bottom:1px solid var(--border,#383856);` +
		`font:600 .8rem -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;overflow-x:auto;white-space:nowrap}` +
		`.openaws-console-bar a{color:var(--text-muted,#9999b5);text-decoration:none;transition:color 150ms ease-out}.openaws-console-bar a.active{color:var(--text,#e8e8f0)}` +
		`@media (hover:hover){.openaws-console-bar a:hover{color:var(--text,#e8e8f0)}}` +
		`.openaws-console-bar .openaws-console-home{color:var(--link,#6bb0ff);margin-right:.5rem}</style>`)
	return b.String()
}

// ---------------------------------------------------------------------------
// Login
// ---------------------------------------------------------------------------

func (a *app) handleLoginForm(w http.ResponseWriter, r *http.Request) {
	if !a.state.snapshot().Onboarded {
		http.Redirect(w, r, "/onboarding", http.StatusSeeOther)
		return
	}
	if !a.cfg.Console.LoginEnabled() || a.loggedIn(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	d := a.newPage(r, "Sign in", "")
	d.Next = safeNext(r.URL.Query().Get("next"))
	a.render(w, "login.html", d)
}

func (a *app) handleLogin(w http.ResponseWriter, r *http.Request) {
	next := safeNext(r.FormValue("next"))
	if !a.state.checkPassword(r.FormValue("password")) {
		time.Sleep(500 * time.Millisecond) // slow down guessing
		http.Redirect(w, r, "/login?error=Invalid+password&next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	}
	if err := a.startSession(w, r); err != nil {
		http.Error(w, "failed to start session", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (a *app) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.state.endSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// safeNext only allows local redirects: an absolute path on this host, with
// no scheme, host, backslash or control characters (browsers strip tab/CR/LF,
// which would turn "/\t/evil.com" into "//evil.com").
func safeNext(next string) string {
	for _, c := range next {
		if c < 0x20 || c == 0x7f || c == '\\' {
			return "/"
		}
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil ||
		!strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return "/"
	}
	out := u.EscapedPath()
	if u.RawQuery != "" {
		out += "?" + u.RawQuery
	}
	return out
}

// ---------------------------------------------------------------------------
// Onboarding
// ---------------------------------------------------------------------------

// onboardingRequest is the onboarding input (form or JSON API).
type onboardingRequest struct {
	Password    string `json:"password"`
	DisplayName string `json:"displayName"`
	Region      string `json:"region"`
	AccountID   string `json:"accountId"`
	// CreateKey creates the first access key on every registered service.
	CreateKey bool   `json:"createKey"`
	KeyLabel  string `json:"keyLabel"`
}

// onboardingResult is returned by the onboarding API.
type onboardingResult struct {
	Credential *admin.Credential `json:"credential,omitempty"`
	Services   []syncResult      `json:"services"`
}

// syncResult reports what happened on one service.
type syncResult struct {
	Service string `json:"service"`
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

func (a *app) handleOnboardingForm(w http.ResponseWriter, r *http.Request) {
	if a.needsPassword() {
		d := a.newPage(r, "Set the console password", "")
		a.render(w, "set_password.html", d)
		return
	}
	if a.state.snapshot().Onboarded {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	d := a.newPage(r, "Welcome", "")
	d.Form = map[string]string{
		"displayName": a.cfg.Console.DisplayName,
		"region":      a.cfg.Console.Region,
		"accountId":   a.cfg.Console.AccountID,
	}
	a.render(w, "onboarding.html", d)
}

func (a *app) handleOnboardingSubmit(w http.ResponseWriter, r *http.Request) {
	if a.needsPassword() {
		a.handleSetPassword(w, r)
		return
	}
	if a.state.snapshot().Onboarded {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	req := onboardingRequest{
		Password:    r.FormValue("password"),
		DisplayName: strings.TrimSpace(r.FormValue("displayName")),
		Region:      strings.TrimSpace(r.FormValue("region")),
		AccountID:   strings.TrimSpace(r.FormValue("accountId")),
		CreateKey:   r.FormValue("createKey") != "",
		KeyLabel:    strings.TrimSpace(r.FormValue("keyLabel")),
	}
	if a.cfg.Console.LoginEnabled() && req.Password != r.FormValue("passwordConfirm") {
		http.Redirect(w, r, "/onboarding?error=Passwords+do+not+match", http.StatusSeeOther)
		return
	}
	res, err := a.onboard(r.Context(), req)
	if err != nil {
		http.Redirect(w, r, "/onboarding?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	if a.cfg.Console.LoginEnabled() {
		if err := a.startSession(w, r); err != nil {
			http.Error(w, "failed to start session", http.StatusInternalServerError)
			return
		}
	}
	d := a.newPage(r, "You're all set", "")
	d.Created = res.Credential
	d.Results = res.Services
	a.render(w, "onboarded.html", d)
}

// handleSetPassword sets the console password when login was enabled after an
// onboarding done without login. Like the first onboarding, whoever reaches the
// console first sets it, so restrict network access until it is done.
func (a *app) handleSetPassword(w http.ResponseWriter, r *http.Request) {
	password := r.FormValue("password")
	if password != r.FormValue("passwordConfirm") {
		http.Redirect(w, r, "/onboarding?error=Passwords+do+not+match", http.StatusSeeOther)
		return
	}
	if len(password) < 12 {
		http.Redirect(w, r, "/onboarding?error="+url.QueryEscape("the console password must be at least 12 characters"), http.StatusSeeOther)
		return
	}
	if err := a.state.setPassword(password); err != nil {
		http.Redirect(w, r, "/onboarding?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	if err := a.startSession(w, r); err != nil {
		http.Error(w, "failed to start session", http.StatusInternalServerError)
		return
	}
	a.log.Info("console password set")
	http.Redirect(w, r, "/?success=Console+password+set", http.StatusSeeOther)
}

func (a *app) handleAPIOnboarding(w http.ResponseWriter, r *http.Request) {
	var req onboardingRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	res, err := a.onboard(r.Context(), req)
	switch {
	case errors.Is(err, errAlreadyOnboarded):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, res)
	}
}

// onboard validates the request, creates the shared access key on every
// registered service and stores the settings.
func (a *app) onboard(ctx context.Context, req onboardingRequest) (*onboardingResult, error) {
	if a.state.snapshot().Onboarded {
		return nil, errAlreadyOnboarded
	}
	if a.cfg.Console.LoginEnabled() && len(req.Password) < 12 {
		return nil, errors.New("the console password must be at least 12 characters")
	}
	st := settings{
		DisplayName: firstNonEmpty(req.DisplayName, a.cfg.Console.DisplayName, "openaws"),
		Region:      firstNonEmpty(req.Region, a.cfg.Console.Region, "us-east-1"),
		AccountID:   firstNonEmpty(req.AccountID, a.cfg.Console.AccountID, "123456789012"),
	}
	res := &onboardingResult{}
	sharedKey := ""
	if req.CreateKey {
		if a.cfg.OpenAWS.Token == "" {
			return nil, errors.New("cannot create access keys: openaws.token is not configured on the console")
		}
		cred, err := newSharedCredential(firstNonEmpty(req.KeyLabel, "onboarding"), st)
		if err != nil {
			return nil, err
		}
		cred.Region = a.signingRegion(cred.Region)
		res.Credential = cred
		res.Services = a.syncCredential(ctx, *cred)
		sharedKey = cred.AccessKeyID
	}
	password := req.Password
	if !a.cfg.Console.LoginEnabled() {
		password = ""
	}
	if err := a.state.onboard(password, st, sharedKey); err != nil {
		return nil, err
	}
	a.log.Infof("console onboarded (displayName=%q, sharedKey=%s)", st.DisplayName, sharedKey)
	return res, nil
}

// newSharedCredential generates an AWS-style key pair that is imported into
// every service, so a single profile works against all of them.
func newSharedCredential(label string, st settings) (*admin.Credential, error) {
	const charset = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	for i := range id {
		id[i] = charset[int(id[i])%len(charset)]
	}
	secret := make([]byte, 20)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	return &admin.Credential{
		Label: label, AccessKeyID: "AKIA" + string(id), SecretAccessKey: hex.EncodeToString(secret),
		Region: st.Region, AccountID: st.AccountID, CreatedAt: time.Now().UTC(),
	}, nil
}

// signingRegion returns the region clients must sign requests with: the
// region shared by every registered service, else fallback.
func (a *app) signingRegion(fallback string) string {
	region := ""
	for _, s := range a.registry.list() {
		if s.Region == "" {
			continue
		}
		if region != "" && region != s.Region {
			return fallback
		}
		region = s.Region
	}
	return firstNonEmpty(region, fallback)
}

// syncCredential imports cred into every registered service with an admin API.
func (a *app) syncCredential(ctx context.Context, cred admin.Credential) []syncResult {
	var out []syncResult
	for _, s := range a.registry.list() {
		if !s.AdminAPI {
			out = append(out, syncResult{Service: s.Name, Message: "admin API disabled on this service"})
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		// SigV4 requests must be signed for the service's own region, so the
		// key records it (the console default only applies when unknown).
		_, err := a.admin(s.APIURL).CreateCredential(cctx, admin.CreateRequest{
			Label: cred.Label, AccessKeyID: cred.AccessKeyID, SecretAccessKey: cred.SecretAccessKey,
			Region: firstNonEmpty(s.Region, cred.Region), AccountID: cred.AccountID,
		})
		cancel()
		if err != nil {
			out = append(out, syncResult{Service: s.Name, Message: err.Error()})
			continue
		}
		out = append(out, syncResult{Service: s.Name, OK: true, Message: "access key created"})
	}
	return out
}

// ---------------------------------------------------------------------------
// Access keys across services
// ---------------------------------------------------------------------------

// serviceKeys lists one service's access keys.
type serviceKeys struct {
	Service string
	Title   string
	Error   string
	Keys    []admin.Credential
}

func (a *app) handleAccessKeys(w http.ResponseWriter, r *http.Request) {
	d := a.newPage(r, "Access keys", "keys")
	d.Keys = a.listKeys(r.Context())
	a.render(w, "access_keys.html", d)
}

func (a *app) listKeys(ctx context.Context) []serviceKeys {
	var out []serviceKeys
	for _, s := range a.views() {
		sk := serviceKeys{Service: s.Name, Title: s.Title}
		if !s.AdminAPI {
			sk.Error = "admin API disabled on this service"
		} else {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			keys, err := a.admin(s.apiURL).ListCredentials(cctx)
			cancel()
			if err != nil {
				sk.Error = err.Error()
			}
			sk.Keys = keys
		}
		out = append(out, sk)
	}
	return out
}

func (a *app) handleCreateAccessKey(w http.ResponseWriter, r *http.Request) {
	st := a.state.snapshot().Settings
	cred, err := newSharedCredential(firstNonEmpty(strings.TrimSpace(r.FormValue("label")), "console"), st)
	if err != nil {
		http.Error(w, "failed to generate key", http.StatusInternalServerError)
		return
	}
	cred.Region = a.signingRegion(cred.Region)
	d := a.newPage(r, "Access keys", "keys")
	d.Created = cred
	d.Results = a.syncCredential(r.Context(), *cred)
	d.Keys = a.listKeys(r.Context())
	a.render(w, "access_keys.html", d)
}

// ---------------------------------------------------------------------------
// Settings
// ---------------------------------------------------------------------------

func (a *app) handleSettings(w http.ResponseWriter, r *http.Request) {
	a.render(w, "settings.html", a.newPage(r, "Settings", "settings"))
}

func (a *app) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	st := settings{
		DisplayName: firstNonEmpty(strings.TrimSpace(r.FormValue("displayName")), "openaws"),
		Region:      firstNonEmpty(strings.TrimSpace(r.FormValue("region")), "us-east-1"),
		AccountID:   firstNonEmpty(strings.TrimSpace(r.FormValue("accountId")), "123456789012"),
	}
	if err := a.state.updateSettings(st); err != nil {
		http.Redirect(w, r, "/settings?error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/settings?success=Settings+saved", http.StatusSeeOther)
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
