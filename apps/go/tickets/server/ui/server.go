// Package ui is the OpenTickets web app: a Linear-style issue tracker built
// on the shared openaws UI base (pkgs/v1/server/ui: layout, styles, CSRF,
// credentials and metrics pages). Pages call the domain engine directly
// (not the API); the acting member is chosen in the sidebar and kept in a
// cookie, so activity and comments are attributed to them.
package ui

import (
	"embed"
	"html/template"
	"io/fs"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed assets/*
var assetFS embed.FS

// Deps are the UI server dependencies.
type Deps struct {
	Engine         *tickets.Engine
	Credentials    credentials.CredentialStore
	EndpointURL    string
	Region         string
	AccountID      string
	MetricsEnabled bool
}

// base is the service identity rendered by the shared layout.
var base = sharedui.Base{
	ServiceName: "OpenTickets",
	NavLinks:    []sharedui.NavLink{{Key: "home", Href: "/", Text: "Workspaces"}},
}

// pageNames lists the service templates; each is parsed with the shared
// layout and the partials.
var pageNames = []string{
	"index.html", "issues.html", "issue.html", "projects.html", "project.html",
	"cycles.html", "cycle.html", "settings.html", "team_settings.html", "webhook.html",
}

func parseTemplates() map[string]*template.Template {
	read := func(name string) string {
		b, err := fs.ReadFile(templateFS, "templates/"+name)
		if err != nil {
			panic(err)
		}
		return string(b)
	}
	partials := read("partials.html")
	pages := map[string]string{
		"credentials.html": sharedui.CredentialsTemplate(),
		"metrics.html":     sharedui.MetricsTemplate(),
		"terraform.html":   sharedui.TerraformTemplate(),
	}
	for _, n := range pageNames {
		pages[n] = partials + read(n)
	}
	return sharedui.ParsePages(pages, funcs())
}

// NewServer creates the UI server on the given port.
func NewServer(port int, deps Deps, log logger.LoggerInterface) *sharedui.Server {
	h := &handler{deps: deps, engine: deps.Engine, log: log, templates: parseTemplates()}
	mux := http.NewServeMux()
	h.routes(mux)
	assets, err := fs.Sub(assetFS, "assets")
	if err != nil {
		panic(err)
	}
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", http.FileServer(http.FS(assets))))
	sharedui.NewCredentialHandler(deps.Credentials, log, deps.EndpointURL, deps.Region, deps.AccountID,
		func(w http.ResponseWriter, cp *sharedui.CredentialsPage) {
			h.render(w, "credentials.html", &page{Page: cp.Page, CredentialsPage: cp})
		}).RegisterRoutes(mux)
	sharedui.MetricRoutes(mux, deps.MetricsEnabled, prometheus.DefaultGatherer, "opentickets_",
		func(w http.ResponseWriter, mp *sharedui.MetricPage) {
			h.render(w, "metrics.html", &page{Page: mp.Page, MetricPage: mp})
		})
	// OpenTickets has no AWS counterpart, hence no hashicorp/aws resources.
	sharedui.TerraformRoutes(mux, sharedui.TerraformOptions{
		Service: "tickets", EndpointURL: deps.EndpointURL, Region: deps.Region,
		Unsupported: "OpenTickets has no AWS counterpart, so the hashicorp/aws provider has no resources for it.",
	}, func(w http.ResponseWriter, tp *sharedui.TerraformPage) {
		h.render(w, "terraform.html", &page{Page: tp.Page, TerraformPage: tp})
	})
	return sharedui.NewServer(port, mux, nil)
}
