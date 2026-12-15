// Package ui is the OpenIAM web dashboard, built on the shared openaws UI
// base (pkgs/v1/server/ui): users, groups, roles, managed policies, OIDC
// identity providers, the policy simulator, plus the shared credentials (root access keys) and
// metrics pages. Pages call the domain engine directly as the account root
// user (the UI is an administrator tool, like the AWS root console).
package ui

import (
	"embed"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	terraform "github.com/tguidoux/openaws/examples/iam/terraform"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

//go:embed templates/*.html
var templateFS embed.FS

// base is the service identity rendered by the shared layout.
var base = sharedui.Base{
	ServiceName: "OpenIAM",
	NavLinks: []sharedui.NavLink{
		{Key: "home", Href: "/", Text: "Dashboard"},
		{Key: "users", Href: "/users", Text: "Users"},
		{Key: "groups", Href: "/groups", Text: "Groups"},
		{Key: "roles", Href: "/roles", Text: "Roles"},
		{Key: "policies", Href: "/policies", Text: "Policies"},
		{Key: "idp", Href: "/identity-providers", Text: "Identity providers"},
		{Key: "simulator", Href: "/simulator", Text: "Simulator"},
	},
}

var templates = parseTemplates()

func parseTemplates() map[string]*template.Template {
	partial := mustRead("templates/partials.html")
	pages := map[string]string{
		"credentials.html": sharedui.CredentialsTemplate(),
		"metrics.html":     sharedui.MetricsTemplate(),
		"terraform.html":   sharedui.TerraformTemplate(),
	}
	entries, err := fs.ReadDir(templateFS, "templates")
	if err != nil {
		panic(err)
	}
	for _, e := range entries {
		if e.Name() == "partials.html" {
			continue
		}
		pages[e.Name()] = mustRead("templates/"+e.Name()) + partial
	}
	return sharedui.ParsePages(pages, template.FuncMap{
		"fmtTime": func(t time.Time) string {
			if t.IsZero() {
				return sharedui.NoTime
			}
			return t.Local().Format("2006-01-02 15:04")
		},
		"fmtTimeOr": sharedui.FormatTimeOr,
		"never":     func() string { return sharedui.Never },
		"pathEsc": url.PathEscape,
	})
}

func mustRead(name string) string {
	data, err := templateFS.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// Server is the OpenIAM web dashboard.
type Server = sharedui.Server

type handler struct {
	engine         *iam.Engine
	log            logger.LoggerInterface
	endpoint       string
	metricsEnabled bool
}

// view is the data passed to every template.
type view struct {
	*sharedui.Page
	*sharedui.CredentialsPage
	*sharedui.MetricPage
	*sharedui.TerraformPage
	V any
	// List is the sort and page of the rendered list (users, groups, ...).
	List sharedui.ListState
}

func (h *handler) render(w http.ResponseWriter, name string, p *sharedui.Page, data any) {
	p.Base = base
	p.MetricsEnabled = h.metricsEnabled
	v := &view{Page: p, V: data}
	if l, ok := data.(sharedui.ListState); ok {
		v.List = l
	}
	switch d := data.(type) {
	case *sharedui.CredentialsPage:
		v.CredentialsPage = d
	case *sharedui.MetricPage:
		v.MetricPage = d
	case *sharedui.TerraformPage:
		v.TerraformPage = d
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates[name].ExecuteTemplate(w, "layout", v); err != nil {
		h.log.Errorf("template execution failed for %s: %v", name, err)
	}
}

func page(r *http.Request, title, nav string) *sharedui.Page {
	return &sharedui.Page{Title: title, Nav: nav, Error: r.URL.Query().Get("error"), Success: r.URL.Query().Get("success")}
}

// redirect sends the browser to path with a success or error flash message.
func redirect(w http.ResponseWriter, r *http.Request, path, success string, err error) {
	q := url.Values{}
	if err != nil {
		q.Set("error", iam.AsError(err).Message)
	} else if success != "" {
		q.Set("success", success)
	}
	if len(q) > 0 {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		path += sep + q.Encode()
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	e := iam.AsError(err)
	if e.Status >= 500 {
		h.log.Errorf("UI request failed: %v", err)
	}
	w.WriteHeader(e.Status)
	h.render(w, "error.html", page(r, sharedui.ErrorTitle(e.Status), ""), sharedui.ErrorPage{
		Message: e.Message, NotFound: e.Status == http.StatusNotFound, BackHref: "/", BackText: "Dashboard",
	})
}

// NewServer creates the UI server on the given port.
func NewServer(port int, engine *iam.Engine, store credentials.CredentialStore, endpointURL, region, accountID string, metricsEnabled bool, log logger.LoggerInterface) *Server {
	h := &handler{engine: engine, log: log, endpoint: endpointURL, metricsEnabled: metricsEnabled}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", h.dashboard)

	mux.HandleFunc("GET /users", h.users)
	mux.HandleFunc("POST /users", h.createUser)
	mux.HandleFunc("GET /users/{name}", h.user)
	mux.HandleFunc("POST /users/{name}/delete", h.deleteUser)
	mux.HandleFunc("POST /users/{name}/keys", h.createKey)
	mux.HandleFunc("POST /users/{name}/keys/{id}/{action}", h.keyAction)
	mux.HandleFunc("POST /users/{name}/groups", h.addToGroup)
	mux.HandleFunc("POST /users/{name}/groups/{group}/remove", h.removeFromGroup)

	mux.HandleFunc("GET /groups", h.groups)
	mux.HandleFunc("POST /groups", h.createGroup)
	mux.HandleFunc("GET /groups/{name}", h.group)
	mux.HandleFunc("POST /groups/{name}/delete", h.deleteGroup)

	mux.HandleFunc("GET /roles", h.roles)
	mux.HandleFunc("POST /roles", h.createRole)
	mux.HandleFunc("GET /roles/{name}", h.role)
	mux.HandleFunc("POST /roles/{name}/delete", h.deleteRole)
	mux.HandleFunc("POST /roles/{name}/trust", h.updateTrust)

	// Policies of users, groups and roles.
	for _, kind := range []string{"users", "groups", "roles"} {
		mux.HandleFunc("POST /"+kind+"/{name}/attach", h.attach)
		mux.HandleFunc("POST /"+kind+"/{name}/detach", h.detach)
		mux.HandleFunc("POST /"+kind+"/{name}/inline", h.putInline)
		mux.HandleFunc("POST /"+kind+"/{name}/inline/{policy}/delete", h.deleteInline)
		if kind != "groups" {
			mux.HandleFunc("POST /"+kind+"/{name}/boundary", h.setBoundary)
		}
		mux.HandleFunc("POST /"+kind+"/bulk", h.bulkEntity)
	}

	mux.HandleFunc("GET /policies", h.policies)
	mux.HandleFunc("POST /policies", h.createPolicy)
	mux.HandleFunc("GET /policy", h.policy)
	mux.HandleFunc("POST /policy/delete", h.deletePolicy)
	mux.HandleFunc("POST /policies/bulk", h.bulkPolicy)
	mux.HandleFunc("POST /policy/versions", h.createVersion)
	mux.HandleFunc("POST /policy/default", h.setDefaultVersion)

	mux.HandleFunc("GET /identity-providers", h.identityProviders)
	mux.HandleFunc("POST /identity-providers", h.createIdentityProvider)
	mux.HandleFunc("POST /identity-providers/bulk", h.bulkProvider)
	mux.HandleFunc("GET /identity-provider", h.identityProvider)
	mux.HandleFunc("POST /identity-provider/delete", h.deleteIdentityProvider)
	mux.HandleFunc("POST /identity-provider/update", h.updateIdentityProvider)
	mux.HandleFunc("POST /identity-provider/jwks", h.putIdentityProviderJWKS)

	mux.HandleFunc("GET /simulator", h.simulator)
	mux.HandleFunc("POST /simulator", h.simulate)

	sharedui.NewCredentialHandler(store, log, endpointURL, region, accountID,
		func(w http.ResponseWriter, cp *sharedui.CredentialsPage) {
			cp.Page.Title = "Root access keys"
			h.render(w, "credentials.html", cp.Page, cp)
		}).RegisterRoutes(mux)
	sharedui.MetricRoutes(mux, metricsEnabled, prometheus.DefaultGatherer, "openiam_",
		func(w http.ResponseWriter, mp *sharedui.MetricPage) {
			h.render(w, "metrics.html", mp.Page, mp)
		})
	sharedui.TerraformRoutes(mux, sharedui.TerraformOptions{
		Service: "iam", EndpointURL: endpointURL, Region: region, Example: terraform.MainTF,
	}, func(w http.ResponseWriter, tp *sharedui.TerraformPage) {
		h.render(w, "terraform.html", tp.Page, tp)
	})
	return sharedui.NewServer(port, mux, nil)
}
