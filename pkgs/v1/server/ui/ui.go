// Package ui provides the shared Web UI foundation used by every openaws
// server: the HTML layout (with service-provided title and nav), the unified
// stylesheet and JavaScript, security-header and CSRF middleware, a shared
// credentials page backed by pkgs/v1/common/credentials, a generic
// Prometheus metrics page and a Terraform page built from the service's
// examples/<svc>/terraform/main.tf. Services register their own pages and routes on
// top of this base.
package ui

import (
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

//go:embed static/* templates/*.html
var assetsFS embed.FS

// Layout returns the shared layout template source. Services parse it together
// with each of their own page templates:
//
//	t := template.Must(template.New("layout").Parse(ui.Layout()))
//	t = template.Must(t.New("index.html").Parse(myPageHTML))
//
// The layout executes the page's "content" definition and expects the page
// data to expose: ServiceName, Title, Nav, NavLinks, MetricsEnabled, Error,
// Success and optionally Refresh, DefaultRefresh and HideRefreshControl —
// satisfied by embedding ui.Page (and its ui.Base). Services that need a different chrome
// can keep their own layout instead.
func Layout() string {
	return mustRead(assetsFS, "templates/layout.html")
}

// CredentialsTemplate returns the shared credentials page template source.
// The page expects data of type *ui.CredentialsPage (or a struct embedding
// it with the same fields).
func CredentialsTemplate() string {
	return mustRead(assetsFS, "templates/credentials.html")
}

// StaticFS returns the embedded static assets (app.js, style.css) shared by
// every service UI, served under /static/ with
// http.StripPrefix("/static/", http.FileServer(http.FS(ui.StaticFS()))).
func StaticFS() embed.FS {
	sub, err := fsSub(assetsFS, "static")
	if err != nil {
		panic(fmt.Sprintf("failed to create static sub-filesystem: %v", err))
	}
	return sub
}

// NavLink is one entry in the shared layout's navigation bar. Key is matched
// against the page's Nav field to highlight the active link.
type NavLink struct {
	Key  string
	Href string
	Text string
}

// Base carries the service identity and navigation rendered by the shared
// layout. It is embedded in each service's page-data struct (usually via
// ui.Page) and filled once at server construction.
type Base struct {
	ServiceName string
	NavLinks    []NavLink
	// DefaultRefresh is the service's default auto-refresh interval in
	// seconds for the panel header's Refresh control (0 = Off). The user's
	// choice, remembered per service in the browser, overrides it.
	DefaultRefresh int
	// HideBuiltinLinks hides the built-in Credentials, Metrics and Terraform nav links
	// (used by the openaws console, which has its own pages).
	HideBuiltinLinks bool
	// TopBar, when set, replaces the standalone top bar (the openaws console
	// lists its registered services there).
	TopBar *TopBar
}

// Page is the data for one rendered page. It embeds the service Base so the
// layout can render the nav; services embed *Page in their own page structs,
// or use it directly for simple pages.
type Page struct {
	Base
	Title          string
	Nav            string
	Error          string
	Success        string
	MetricsEnabled bool
	CLIEnvVars     string
	// Refresh, when > 0, auto-refreshes this page every N seconds (live
	// status pages, e.g. a deployment in progress) unless the user picked an
	// interval in the Refresh control. The content is swapped in place, never
	// reloaded.
	Refresh int
	// HideRefreshControl hides the panel header's Refresh control on static
	// pages (Terraform, CLI setup, forms) where there is no data to refresh.
	HideRefreshControl bool
	Data               any
	// Crumbs are the ancestor pages between the service home and this page
	// (e.g. a metric's namespace), rendered in the breadcrumb.
	Crumbs []NavLink
	// Form holds the submitted values when a form is re-rendered after a
	// validation error, so the user keeps what they typed.
	Form map[string]string
	// FieldErrors maps a form field name to its error, rendered under the
	// field by the shared "fieldError" template.
	FieldErrors map[string]string
}

// ShowRefreshControl reports whether the panel header shows the Refresh
// control: every page with a panel header unless HideRefreshControl is set or
// the page re-renders a submitted form (its URL only accepts the POST).
func (p Page) ShowRefreshControl() bool {
	return !p.HideRefreshControl && p.Form == nil && len(p.FieldErrors) == 0 && p.ShowSideNav() && p.Title != ""
}

// FormValue returns the re-rendered value of a form field, or def.
func (p Page) FormValue(name, def string) string {
	if v, ok := p.Form[name]; ok {
		return v
	}
	return def
}

// FieldError returns the validation error of a form field ("" when none).
func (p Page) FieldError(name string) string {
	return p.FieldErrors[name]
}

// CredentialView is the view-model for a credential in the shared
// credentials template. SecretAccessKey and ExportCommands are only
// populated for a credential that was just created (shown once).
type CredentialView struct {
	ID              string
	Label           string
	AccessKeyID     string
	SecretAccessKey string
	Region          string
	AccountID       string
	CreatedAt       string
	ExportCommands  string
}

// CredentialsPage is the data for the shared credentials template. Services
// needing extra fields on the page embed *CredentialsPage in their own
// struct.
type CredentialsPage struct {
	*Page
	// Credentials are the stored credentials (without secrets).
	Credentials []CredentialView
	// Created is the credential that was just created, with its secret
	// (shown once).
	Created *CredentialView
	// Region and AccountID are the defaults offered in the create form.
	Region    string
	AccountID string
	// IAMManaged is set when OpenIAM authenticates the service: the page
	// explains that these keys are not used and offers no create form.
	IAMManaged bool
	// RedirectedFrom is the title of the service whose Credentials page sent
	// the user here (the openaws console redirects IAM-managed services to
	// OpenIAM's Credentials page with ?from=<service>).
	RedirectedFrom string
}

// NewCredentialView builds a CredentialView from a stored credential.
// withSecret controls whether the secret access key (visible only at
// creation time) is included.
func NewCredentialView(c *credentials.Credential, endpointURL string, withSecret bool) CredentialView {
	v := CredentialView{
		ID:          c.ID,
		Label:       c.Label,
		AccessKeyID: c.AccessKeyID,
		Region:      c.Region,
		AccountID:   c.AccountID,
		CreatedAt:   FormatTime(c.CreatedAt),
	}
	if withSecret {
		v.SecretAccessKey = c.SecretAccessKey
		v.ExportCommands = fmt.Sprintf(
			"export AWS_ACCESS_KEY_ID=%q\nexport AWS_SECRET_ACCESS_KEY=%q\nexport AWS_DEFAULT_REGION=%q\nexport AWS_ENDPOINT_URL=%q",
			c.AccessKeyID, c.SecretAccessKey, c.Region, endpointURL)
	}
	return v
}

// CredentialHandler serves the shared credentials pages against a credential
// store. Create it with NewCredentialHandler and register it with
// RegisterRoutes (or wire the individual methods when the service's route
// shape differs, e.g. SQS's POST /credentials/create).
type CredentialHandler struct {
	store       credentials.CredentialStore
	log         logger.LoggerInterface
	endpointURL string
	region      string
	accountID   string
	render      func(http.ResponseWriter, *CredentialsPage)
}

// NewCredentialHandler creates the shared credentials handler.
// endpointURL is the service API endpoint shown in the export commands;
// region and accountID are the defaults offered in the create form.
// render executes the service's credentials template (usually the shared
// ui.CredentialsTemplate parsed with the service layout).
func NewCredentialHandler(store credentials.CredentialStore, log logger.LoggerInterface, endpointURL, region, accountID string, render func(http.ResponseWriter, *CredentialsPage)) *CredentialHandler {
	return &CredentialHandler{
		store: store, log: log,
		endpointURL: endpointURL, region: region, accountID: accountID,
		render: render,
	}
}

// RegisterRoutes registers the shared credentials pages and JSON API on mux:
//
//	GET  /credentials            — list credentials
//	POST /credentials            — create credential (form: label, region, accountId)
//	POST /credentials/{id}/delete — delete a credential
//	GET  /api/credentials        — JSON list for auto-refresh (secrets never included)
func (h *CredentialHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /credentials", h.List)
	mux.HandleFunc("POST /credentials", h.Create)
	mux.HandleFunc("POST /credentials/{id}/delete", h.Delete)
	mux.HandleFunc("GET /api/credentials", h.ListAPI)
}

// page builds the credentials page data from the store.
func (h *CredentialHandler) page(r *http.Request, created *credentials.Credential) (*CredentialsPage, error) {
	creds, err := h.store.List()
	p := &CredentialsPage{
		Page:           &Page{Title: "Credentials", Nav: "credentials"},
		Region:         h.region,
		AccountID:      h.accountID,
		IAMManaged:     IAMManagedFromContext(r.Context()),
		RedirectedFrom: redirectedFrom(r.URL.Query().Get("from")),
	}
	for _, c := range creds {
		p.Credentials = append(p.Credentials, NewCredentialView(c, h.endpointURL, false))
	}
	if created != nil {
		v := NewCredentialView(created, h.endpointURL, true)
		p.Created = &v
		// A refresh would drop the secret, which is shown only once.
		p.HideRefreshControl = true
	}
	p.Error = r.URL.Query().Get("error")
	p.Success = r.URL.Query().Get("success")
	return p, err
}

// RequireRoot reports whether the signed-in principal may manage the
// service's credential store (root access keys on OpenIAM). It writes a 403
// and returns false otherwise. Open UIs (auth disabled) are allowed.
func RequireRoot(w http.ResponseWriter, r *http.Request) bool {
	if p, ok := PrincipalFromContext(r.Context()); ok && !p.Root {
		http.Error(w, "Forbidden: only the account root user can manage these access keys", http.StatusForbidden)
		return false
	}
	return true
}

// List renders the credentials page.
func (h *CredentialHandler) List(w http.ResponseWriter, r *http.Request) {
	if !RequireRoot(w, r) {
		return
	}
	p, err := h.page(r, nil)
	if err != nil {
		h.log.Errorf("failed to list credentials: %v", err)
	}
	h.render(w, p)
}

// Create creates a credential from the POST form (label, region, accountId)
// and re-renders the page with the secret shown once.
func (h *CredentialHandler) Create(w http.ResponseWriter, r *http.Request) {
	if !RequireRoot(w, r) {
		return
	}
	if IAMManagedFromContext(r.Context()) {
		// The API would reject the key: OpenIAM authenticates every request.
		http.Redirect(w, r, "/credentials?error="+url.QueryEscape(iamManagedCreateError), http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Redirect(w, r, "/credentials?error=Invalid+form+data", http.StatusSeeOther)
		return
	}
	region := strings.TrimSpace(r.FormValue("region"))
	if region == "" {
		region = h.region
	}
	accountID := strings.TrimSpace(r.FormValue("accountId"))
	if accountID == "" {
		accountID = h.accountID
	}
	cred, err := h.store.Create(r.FormValue("label"), region, accountID)
	if err != nil {
		h.log.Errorf("failed to create credential: %v", err)
		http.Redirect(w, r, "/credentials?error=Failed+to+create+credential", http.StatusSeeOther)
		return
	}
	h.log.Infof("created credential %q (label=%s, access key %s) from the UI by %s (%s)",
		cred.ID, cred.Label, cred.AccessKeyID, principalName(r), r.RemoteAddr)
	p, _ := h.page(r, cred)
	p.Success = "Credential created. Copy the secret access key now — it won't be shown again."
	h.render(w, p)
}

// Delete removes the credential whose ID is the {id} path value.
func (h *CredentialHandler) Delete(w http.ResponseWriter, r *http.Request) {
	if !RequireRoot(w, r) {
		return
	}
	id := r.PathValue("id")
	if err := h.store.Delete(id); err != nil {
		h.log.Errorf("failed to delete credential %q: %v", id, err)
		http.Redirect(w, r, "/credentials?error=Failed+to+delete+credential", http.StatusSeeOther)
		return
	}
	h.log.Infof("deleted credential %q from the UI by %s (%s)", id, principalName(r), r.RemoteAddr)
	http.Redirect(w, r, "/credentials?success=Credential+deleted", http.StatusSeeOther)
}

// ListAPI returns the credentials as JSON for auto-refresh. Secrets are never
// included.
func (h *CredentialHandler) ListAPI(w http.ResponseWriter, r *http.Request) {
	if !RequireRoot(w, r) {
		return
	}
	creds, err := h.store.List()
	if err != nil {
		h.log.Errorf("failed to list credentials: %v", err)
		http.Error(w, `{"error":"failed to list credentials"}`, http.StatusInternalServerError)
		return
	}
	items := make([]CredentialView, 0, len(creds))
	for _, c := range creds {
		items = append(items, NewCredentialView(c, h.endpointURL, false))
	}
	writeJSON(w, items)
}

// iamManagedCreateError explains why an IAM-managed service refuses to
// create keys in its own store.
const iamManagedCreateError = "OpenIAM is enabled: this service only accepts OpenIAM access keys. Create keys in OpenIAM (Credentials for root keys, Users for IAM users) or on the openaws console's Access keys page."

// redirectedFrom validates the ?from= service name set by the console
// redirect, so only a plain service name is echoed on the page.
func redirectedFrom(name string) string {
	if name == "" || len(name) > 32 {
		return ""
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return ""
		}
	}
	return name
}

func principalName(r *http.Request) string {
	if p, ok := PrincipalFromContext(r.Context()); ok {
		return p.Name
	}
	return "anonymous (UI auth disabled)"
}

// ---------------------------------------------------------------------------
// Template helpers
// ---------------------------------------------------------------------------

// ThemeToggle is the theme switch button rendered in the shared layout and
// in the console bar the openaws console injects above proxied service UIs.
const ThemeToggle = `<button type="button" class="btn btn-icon" data-theme-toggle title="Toggle theme" aria-label="Toggle theme">` +
	`<svg class="theme-icon-dark" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/></svg>` +
	`<svg class="theme-icon-light" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41"/></svg>` +
	`</button>`

// Funcs returns the template function map shared by service UIs (path
// escaping, time formatting, joins, lists). Services may add their own
// entries on top (e.g. SSM's statusClass badge helper).
func Funcs() template.FuncMap {
	return template.FuncMap{
		"pathEscape":      pathEscape,
		"queryEscape":     queryEscape,
		"fmtGoTime":       fmtGoTime,
		"fmtTime":         FormatTime,
		"fmtTimeOr":       FormatTimeOr,
		"ago":             func(t time.Time) string { return Ago(t, time.Now()) },
		"never":           func() string { return Never },
		"join":            strings.Join,
		"lower":           strings.ToLower,
		"humanize":        Humanize,
		"plural":          Plural,
		"icon":            Icon,
		"list":            func(items ...string) []string { return items },
		"themeToggle":     func() template.HTML { return template.HTML(ThemeToggle) },
		"serviceGlyph":    ServiceGlyph,
		"serviceCategory": ServiceCategory,
		"categorySlug":    CategorySlug,
		"copyCell":        CopyCell,
		"copyLink":        CopyLink,
		"middle":          MiddleEllipsis,
		"selectCell":      SelectCell,
		"selectCellForm":  SelectCellForm,
		"bulkBar":         BulkBar,
		"history":         NewHistory,
		"historyMore":     NewHistoryMore,
		"historyAgo":      func(t time.Time) string { return Ago(t, time.Now()) },
		"sortHeader":      SortHeader,
		"pager":           Pager,
		"bulkAction": func(value, label string, danger bool) BulkAction {
			return BulkAction{Value: value, Label: label, Danger: danger}
		},
		"bulkConfirm": func(value, label, confirm string, danger bool) BulkAction {
			return BulkAction{Value: value, Label: label, Confirm: confirm, Danger: danger}
		},
	}
}

// fieldErrorTemplate renders a field's validation error under it:
//
//	<input id="name" name="name" value="{{.FormValue "name" ""}}" {{if .FieldError "name"}}aria-invalid="true" aria-describedby="name-error"{{end}}>
//	{{template "fieldError" (list "name" (.FieldError "name"))}}
const fieldErrorTemplate = `{{define "fieldError"}}{{if index . 1}}<p class="field-error" id="{{index . 0}}-error">{{index . 1}}</p>{{end}}{{end}}`

// Humanize turns an API enum (READY_FOR_DEPLOYMENT, IMMUTABLE, disabled)
// into sentence case for display ("Ready for deployment").
func Humanize(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "_", " "))
	if s == "" {
		return s
	}
	s = strings.ToLower(s)
	return strings.ToUpper(s[:1]) + s[1:]
}

// Plural returns "1 queue" or "3 queues" (regular plurals only).
func Plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// icons are the shared 16px stroke icons used inside buttons.
var icons = map[string]string{
	"plus":  `<path d="M8 3.5v9M3.5 8h9"/>`,
	"close": `<path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/>`,
	"back":  `<path d="M9.5 4L5.5 8l4 4"/>`,
	"up":    `<path d="M4 9.5L8 5.5l4 4"/>`,
	"down":  `<path d="M4 6.5l4 4 4-4"/>`,
	"copy":  `<rect x="5.5" y="5.5" width="7" height="7" rx="1.5"/><path d="M3.5 10.5v-6a1 1 0 0 1 1-1h6"/>`,
	"check": `<path d="M3.5 8.5l3 3 6-7"/>`,
}

// Icon renders a shared stroke icon (plus, close, back, up, down, copy, check)
// sized to the text.
func Icon(name string) template.HTML {
	return template.HTML(`<svg class="oa-icon" viewBox="0 0 16 16" aria-hidden="true">` + icons[name] + `</svg>`)
}

// ParsePages parses the shared layout together with the given page template
// sources and returns a map keyed by page name. Every page is parsed into its
// own *template.Template instance so {{define "content"}} blocks don't
// conflict across pages. Extra funcs are merged over the shared Funcs().
func ParsePages(pages map[string]string, extra template.FuncMap) map[string]*template.Template {
	layout := Layout() + fieldErrorTemplate + historyTemplate + errorPageTemplate
	funcs := Funcs()
	for k, v := range extra {
		funcs[k] = v
	}
	out := make(map[string]*template.Template, len(pages))
	for name, body := range pages {
		t := template.Must(template.New("layout").Funcs(funcs).Parse(layout))
		out[name] = template.Must(t.New(name).Parse(body))
	}
	return out
}

func writeJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	_ = jsonEncode(w, data)
}

// WriteJSON writes data as a JSON response. Shared by service UI handlers
// for their JSON API endpoints.
func WriteJSON(w http.ResponseWriter, data any) {
	writeJSON(w, data)
}
