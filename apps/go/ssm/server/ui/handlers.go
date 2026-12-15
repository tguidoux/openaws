package ui

import (
	"embed"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	terraform "github.com/tguidoux/openaws/examples/ssm/terraform"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/commands"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/documents"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/instances"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/kms"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/parameters"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/sessions"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/tags"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/types"
)

//go:embed templates/*.html
var templatesFS embed.FS

// pages lists every SSM page template; each is parsed together with the
// shared layout. The credentials and metrics pages use the shared templates.
var pages = map[string]string{
	"parameters.html":     mustRead("templates/parameters.html"),
	"parameter.html":      mustRead("templates/parameter.html"),
	"parameter_form.html": mustRead("templates/parameter_form.html"),
	"documents.html":      mustRead("templates/documents.html"),
	"document.html":       mustRead("templates/document.html"),
	"document_form.html":  mustRead("templates/document_form.html"),
	"instances.html":      mustRead("templates/instances.html"),
	"commands.html":       mustRead("templates/commands.html"),
	"command_form.html":   mustRead("templates/command_form.html"),
	"command.html":        mustRead("templates/command.html"),
	"sessions.html":       mustRead("templates/sessions.html"),
	"keys.html":           mustRead("templates/keys.html"),
	"credentials.html":    sharedui.CredentialsTemplate(),
	"metrics.html":        sharedui.MetricsTemplate(),
	"terraform.html":      sharedui.TerraformTemplate(),
}

var funcs = template.FuncMap{
	"fmtTime": func(t *types.Timestamp) string {
		if t == nil {
			return sharedui.NoTime
		}
		return sharedui.FormatTime(t.Time)
	},
	"statusClass": func(status string) string {
		switch status {
		case "Success", "Online", "Connected":
			return "badge-success"
		case "Failed", "TimedOut", "ConnectionLost", "Cancelled", "Terminated":
			return "badge-danger"
		case "InProgress", "Pending", "Cancelling", "Delayed", "Connecting", "Disconnected", "Terminating":
			return "badge-warning"
		}
		return "badge-standard"
	},
}

var templates = sharedui.ParsePages(pages, funcs)

// mustRead reads one of this package's embedded page templates.
func mustRead(name string) string {
	b, err := templatesFS.ReadFile(name)
	if err != nil {
		panic(fmt.Sprintf("failed to read template %s: %v", name, err))
	}
	return string(b)
}

// navLinks are the SSM navigation entries; the shared layout appends the
// Credentials link and (when enabled) the Metrics link.
var navLinks = []sharedui.NavLink{
	{Key: "parameters", Href: "/parameters", Text: "Parameters"},
	{Key: "documents", Href: "/documents", Text: "Documents"},
	{Key: "instances", Href: "/instances", Text: "Fleet"},
	{Key: "commands", Href: "/commands", Text: "Run Command"},
	{Key: "sessions", Href: "/sessions", Text: "Sessions"},
	{Key: "keys", Href: "/keys", Text: "KMS Keys"},
}

// Deps are the services and settings the UI needs.
type Deps struct {
	Parameters     *parameters.Service
	Documents      *documents.Service
	Instances      *instances.Service
	Commands       *commands.Service
	Sessions       *sessions.Service
	KMS            *kms.Service
	Tags           *tags.Service
	Credentials    credentials.CredentialStore
	EndpointURL    string
	Region         string
	AccountID      string
	MetricsEnabled bool
}

// handler holds dependencies for UI HTTP handlers.
type handler struct {
	Deps
	log   logger.LoggerInterface
	creds *sharedui.CredentialHandler
}

func newHandler(d Deps, log logger.LoggerInterface) *handler {
	h := &handler{Deps: d, log: log}
	h.creds = sharedui.NewCredentialHandler(
		d.Credentials, log, d.EndpointURL, d.Region, d.AccountID,
		func(w http.ResponseWriter, cp *sharedui.CredentialsPage) {
			h.decorateSharedPage(cp.Page)
			h.render(w, "credentials.html", &page{Page: cp.Page, CredentialsPage: cp})
		},
	)
	return h
}

func (h *handler) routes(mux *http.ServeMux) {
	for _, list := range []string{"parameters", "documents", "instances", "activations", "commands", "sessions"} {
		mux.HandleFunc("POST /"+list+"/bulk", h.handleBulk)
	}
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/parameters", http.StatusSeeOther)
	})
	h.parameterRoutes(mux)
	if h.Documents != nil {
		h.documentRoutes(mux)
	}
	if h.Instances != nil && h.Commands != nil {
		h.fleetRoutes(mux)
	}
	if h.Sessions != nil {
		h.sessionRoutes(mux)
	}
	h.keyRoutes(mux)
	h.creds.RegisterRoutes(mux)
	sharedui.MetricRoutes(mux, h.MetricsEnabled, prometheus.DefaultGatherer, "openssm_",
		func(w http.ResponseWriter, mp *sharedui.MetricPage) {
			h.decorateSharedPage(mp.Page)
			h.render(w, "metrics.html", &page{Page: mp.Page, MetricPage: mp})
		})
	sharedui.TerraformRoutes(mux, sharedui.TerraformOptions{
		Service: "ssm", EndpointURL: h.EndpointURL, Region: h.Region, Example: terraform.MainTF,
	}, func(w http.ResponseWriter, tp *sharedui.TerraformPage) {
		h.decorateSharedPage(tp.Page)
		h.render(w, "terraform.html", &page{Page: tp.Page, TerraformPage: tp})
	})
}

// decorateSharedPage fills the service identity and metrics flag on a page
// built by the shared credentials/metrics handlers.
func (h *handler) decorateSharedPage(p *sharedui.Page) {
	p.Base = sharedui.Base{ServiceName: "OpenSSM", NavLinks: navLinks}
	p.MetricsEnabled = h.MetricsEnabled
}

// page is the data passed to every template. The shared credentials and
// metrics pages carry their own payload alongside the shared base page;
// embedding *Page would conflict, so the shared pages are held by pointer
// and the layout reads the outermost embedded fields.
type page struct {
	*sharedui.Page
	*sharedui.CredentialsPage
	*sharedui.MetricPage
	*sharedui.TerraformPage
}

// newPage returns a page with the flash messages and CLI env vars filled
// from the request.
func (h *handler) newPage(r *http.Request, title, nav string, data any) *page {
	return &page{Page: &sharedui.Page{
		Base:           sharedui.Base{ServiceName: "OpenSSM", NavLinks: navLinks},
		Title:          title,
		Nav:            nav,
		Error:          r.URL.Query().Get("error"),
		Success:        r.URL.Query().Get("success"),
		MetricsEnabled: h.MetricsEnabled,
		CLIEnvVars: fmt.Sprintf("export AWS_ENDPOINT_URL=%q\nexport AWS_DEFAULT_REGION=%q",
			h.EndpointURL, h.Region),
		Data: data,
	}}
}

func (h *handler) render(w http.ResponseWriter, name string, p *page) {
	t, ok := templates[name]
	if !ok {
		http.Error(w, "Template not found", http.StatusInternalServerError)
		return
	}
	if strings.HasSuffix(name, "_form.html") {
		p.HideRefreshControl = true // create/edit forms have no data to refresh
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(w, "layout", p); err != nil {
		h.log.Errorf("template execution failed for %s: %v", name, err)
	}
}

// redirect sends the browser to target with a flash message.
func redirect(w http.ResponseWriter, r *http.Request, target, kind, msg string) {
	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}
	if msg != "" {
		target += sep + kind + "=" + url.QueryEscape(msg)
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// errorMessage renders an SSM error for a page flash: its message in words,
// without the wire code (the APIs keep "Code: message").
func errorMessage(err error) string {
	return sharedui.MessageOf(err)
}

func writeJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	sharedui.WriteJSON(w, data)
}

func writeJSONError(w http.ResponseWriter, msg string, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	sharedui.WriteJSON(w, map[string]string{"error": msg})
}
