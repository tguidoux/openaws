// Package ui is the OpenECR web dashboard, built on the shared openaws UI
// base (pkgs/v1/server/ui): layout, styles, credentials and metrics pages.
//
// Pages talk to the domain engine directly (no wire protocol).
package ui

import (
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	terraform "github.com/tguidoux/openaws/examples/ecr/terraform"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

//go:embed templates/*.html
var templateFS embed.FS

// base is the service identity rendered by the shared layout.
var base = sharedui.Base{
	ServiceName: "OpenECR",
	NavLinks: []sharedui.NavLink{
		{Key: "repos", Href: "/", Text: "Repositories"},
		{Key: "pullthrough", Href: "/pullthrough", Text: "Pull-through"},
		{Key: "registry", Href: "/registry", Text: "Registry"},
	},
}

// templates holds every page; "partials.html" is a partial included by the
// service pages (it is not a page itself).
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
	return sharedui.ParsePages(pages, funcs)
}

func mustRead(name string) string {
	data, err := templateFS.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return string(data)
}

var funcs = template.FuncMap{
	"bytes": func(n int64) string {
		switch {
		case n >= 1<<30:
			return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
		case n >= 1<<20:
			return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
		case n >= 1<<10:
			return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
		default:
			return fmt.Sprintf("%d B", n)
		}
	},
	"fmtTime": func(t time.Time) string {
		if t.IsZero() {
			return "—"
		}
		return t.Local().Format("2006-01-02 15:04:05")
	},
	"json": func(v any) string {
		return fmt.Sprint(v)
	},
	"shortDigest": func(d string) string {
		if len(d) > 19 {
			return d[:19] + "…"
		}
		return d
	},
	"add": func(a, b int) int { return a + b },
}

// Server is the OpenECR web dashboard.
type Server = sharedui.Server

// NewServer creates the UI server on the given port.
func NewServer(port int, engine *ecr.Engine, store credentials.CredentialStore, endpointURL, region, accountID string, metricsEnabled bool, log logger.LoggerInterface) *Server {
	h := &handler{engine: engine, log: log, endpoint: endpointURL, region: region, metricsEnabled: metricsEnabled}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", h.index)
	mux.HandleFunc("POST /repos", h.createRepo)
	// Repository names contain slashes, so the /repos/... routes are
	// dispatched manually from one wildcard pattern.
	mux.HandleFunc("POST /repos-bulk", h.bulkRepos)
	mux.HandleFunc("/repos/{name...}", h.routeRepo)
	mux.HandleFunc("GET /pullthrough", h.pullThroughPage)
	mux.HandleFunc("POST /pullthrough", h.createPullThrough)
	mux.HandleFunc("POST /pullthrough/{prefix}/delete", h.deletePullThrough)
	mux.HandleFunc("POST /pullthrough-bulk", h.bulkPullThrough)
	mux.HandleFunc("GET /registry", h.registryPage)
	mux.HandleFunc("POST /registry/policy", h.saveRegistryPolicy)
	mux.HandleFunc("POST /registry/scanning", h.saveScanning)

	sharedui.NewCredentialHandler(store, log, endpointURL, region, accountID,
		func(w http.ResponseWriter, cp *sharedui.CredentialsPage) {
			h.render(w, "credentials.html", cp.Page, cp)
		}).RegisterRoutes(mux)
	sharedui.MetricRoutes(mux, metricsEnabled, prometheus.DefaultGatherer, "openecr_",
		func(w http.ResponseWriter, mp *sharedui.MetricPage) {
			h.render(w, "metrics.html", mp.Page, mp)
		})
	sharedui.TerraformRoutes(mux, sharedui.TerraformOptions{
		Service: "ecr", EndpointURL: endpointURL, Region: region, Example: terraform.MainTF,
	}, func(w http.ResponseWriter, tp *sharedui.TerraformPage) {
		h.render(w, "terraform.html", tp.Page, tp)
	})
	return sharedui.NewServer(port, mux, nil)
}

// redirect sends the browser to path with a success or error flash message.
func redirect(w http.ResponseWriter, r *http.Request, path, success string, err error) {
	q := url.Values{}
	if err != nil {
		q.Set("error", ecr.AsError(err).Message)
	} else if success != "" {
		q.Set("success", success)
	}
	if len(q) > 0 {
		if strings.Contains(path, "?") {
			path += "&" + q.Encode()
		} else {
			path += "?" + q.Encode()
		}
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

// repoPath is the UI path of a repository.
func repoPath(name string) string { return "/repos/" + name }
