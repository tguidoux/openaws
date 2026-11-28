// Package ui is the OpenTickets web dashboard, built on the shared openaws UI
// base (pkgs/v1/server/ui): layout, styles, credentials and metrics pages.
// Add service pages to `pages` and routes to NewServer.
package ui

import (
	_ "embed"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

//go:embed templates/index.html
var indexHTML string

// base is the service identity rendered by the shared layout. Add a NavLink
// for every page you add.
var base = sharedui.Base{
	ServiceName: "OpenTickets",
	NavLinks:    []sharedui.NavLink{{Key: "home", Href: "/", Text: "Home"}},
}

var templates = sharedui.ParsePages(map[string]string{
	"index.html":       indexHTML,
	"credentials.html": sharedui.CredentialsTemplate(),
	"metrics.html":     sharedui.MetricsTemplate(),
}, nil)

// page is the data passed to every template (see the ssm and sqs UIs for
// richer examples).
type page struct {
	*sharedui.Page
	*sharedui.CredentialsPage
	*sharedui.MetricPage
}

// NewServer creates the UI server on the given port.
func NewServer(port int, store credentials.CredentialStore, endpointURL, region, accountID string, metricsEnabled bool, log logger.LoggerInterface) *sharedui.Server {
	render := func(w http.ResponseWriter, name string, p *page) {
		p.Page.Base = base
		p.Page.MetricsEnabled = metricsEnabled
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := templates[name].ExecuteTemplate(w, "layout", p); err != nil {
			log.Errorf("template execution failed for %s: %v", name, err)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		render(w, "index.html", &page{Page: &sharedui.Page{Title: "Home", Nav: "home", Data: endpointURL}})
	})
	sharedui.NewCredentialHandler(store, log, endpointURL, region, accountID,
		func(w http.ResponseWriter, cp *sharedui.CredentialsPage) {
			render(w, "credentials.html", &page{Page: cp.Page, CredentialsPage: cp})
		}).RegisterRoutes(mux)
	sharedui.MetricRoutes(mux, metricsEnabled, prometheus.DefaultGatherer, "opentickets_",
		func(w http.ResponseWriter, mp *sharedui.MetricPage) {
			render(w, "metrics.html", &page{Page: mp.Page, MetricPage: mp})
		})
	return sharedui.NewServer(port, mux, nil)
}
