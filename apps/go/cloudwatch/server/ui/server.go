// Package ui is the OpenCloudWatch web dashboard, built on the shared openaws
// UI base (pkgs/v1/server/ui): a metric browser (namespaces -> metrics), a
// metric page with a chart, dashboards (list, grid editor, widgets in every
// query language, read-only share links), an alarms page, an intake setup page, plus the shared
// credentials and metrics pages. Pages show the account selected with
// ?account= (default: cloudwatch.accountId).
package ui

import (
	_ "embed"
	"html/template"
	"net/http"
	"sort"

	"github.com/prometheus/client_golang/prometheus"

	terraform "github.com/tguidoux/openaws/examples/cloudwatch/terraform"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/dashboard"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

var (
	//go:embed templates/index.html
	indexHTML string
	//go:embed templates/namespace.html
	namespaceHTML string
	//go:embed templates/metric.html
	metricHTML string
	//go:embed templates/intake.html
	intakeHTML string
	//go:embed templates/alarms.html
	alarmsHTML string
	//go:embed templates/alarm.html
	alarmHTML string
	//go:embed templates/dashboards.html
	dashboardsHTML string
	//go:embed templates/dashboard.html
	dashboardHTML string
	//go:embed templates/dashboard.js
	dashboardJS string
	//go:embed templates/dashboard.css
	dashboardCSS string
)

var base = sharedui.Base{
	ServiceName: "OpenCloudWatch",
	NavLinks: []sharedui.NavLink{
		{Key: "home", Href: "/", Text: "Namespaces"},
		{Key: "dashboards", Href: "/dashboards", Text: "Dashboards"},
		{Key: "alarms", Href: "/alarms", Text: "Alarms"},
		{Key: "intake", Href: "/intake", Text: "Intake setup"},
	},
}

var templates = sharedui.ParsePages(map[string]string{
	"index.html":       indexHTML,
	"namespace.html":   namespaceHTML + dimChipsTemplate,
	"metric.html":      metricHTML + dimChipsTemplate,
	"intake.html":      intakeHTML,
	"alarms.html":      alarmsHTML + dimChipsTemplate,
	"alarm.html":       alarmHTML + dimChipsTemplate,
	"dashboards.html":  dashboardsHTML,
	"dashboard.html":   dashboardHTML,
	"credentials.html": sharedui.CredentialsTemplate(),
	"metrics.html":     sharedui.MetricsTemplate(),
	"terraform.html":   sharedui.TerraformTemplate(),
}, template.FuncMap{
	// The dashboard editor's script and styles are inlined so the page
	// also works for read-only share links (served without sign-in).
	"dashboardJS":  func() template.JS { return template.JS(dashboardJS) },
	"dashboardCSS": func() template.CSS { return template.CSS(dashboardCSS) },
})

// Intakes describes the enabled intakes (setup page).
type Intakes struct {
	APIKeyRequired      bool
	Datadog             bool
	DatadogNamespace    string
	OTLP                bool
	OTLPNamespace       string
	OTLPGRPCPort        int
	RemoteWrite         bool
	PrometheusNamespace string
	PromQL              bool
	StatsDPort          int
	StatsDNamespace     string
}

// Options configures the UI server.
type Options struct {
	Port           int
	Engine         *cloudwatch.Engine
	Credentials    credentials.CredentialStore
	EndpointURL    string
	Region         string
	AccountID      string
	MetricsEnabled bool
	Intakes        Intakes
	// PromQL evaluates the PromQL queries of dashboard widgets (nil when
	// the Prometheus query API is disabled).
	PromQL dashboard.PromQLFunc
	// IAM, when OpenIAM is enforced, authorizes the dashboard actions of
	// the signed-in principal (cloudwatch:GetDashboard, PutDashboard,
	// GetMetricData, ...), so the UI never shows or changes more than the
	// API would allow.
	IAM *iamauth.Enforcement
	Log logger.LoggerInterface
}

// page is the data passed to every template.
type page struct {
	*sharedui.Page
	*sharedui.CredentialsPage
	*sharedui.MetricPage
	*sharedui.TerraformPage
	Account  string
	Accounts []string
}

type server struct {
	opts Options
}

// NewServer creates the UI server.
func NewServer(opts Options) *sharedui.Server {
	s := &server{opts: opts}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /namespaces/{ns...}", s.namespace)
	mux.HandleFunc("GET /series/{id}", s.series)
	mux.HandleFunc("POST /series/{id}/delete", s.deleteSeries)
	mux.HandleFunc("GET /api/series/{id}/data", s.seriesData)
	mux.HandleFunc("GET /intake", s.intake)
	mux.HandleFunc("GET /alarms", s.alarms)
	mux.HandleFunc("GET /alarm", s.alarm)
	s.dashboardRoutes(mux)
	sharedui.NewCredentialHandler(opts.Credentials, opts.Log, opts.EndpointURL, opts.Region, opts.AccountID,
		func(w http.ResponseWriter, cp *sharedui.CredentialsPage) {
			s.render(w, "credentials.html", &page{Page: cp.Page, CredentialsPage: cp})
		}).RegisterRoutes(mux)
	sharedui.MetricRoutes(mux, opts.MetricsEnabled, prometheus.DefaultGatherer, "opencloudwatch_",
		func(w http.ResponseWriter, mp *sharedui.MetricPage) {
			s.render(w, "metrics.html", &page{Page: mp.Page, MetricPage: mp})
		})
	sharedui.TerraformRoutes(mux, sharedui.TerraformOptions{
		Service: "cloudwatch", EndpointURL: opts.EndpointURL, Region: opts.Region, Example: terraform.MainTF,
	}, func(w http.ResponseWriter, tp *sharedui.TerraformPage) {
		s.render(w, "terraform.html", &page{Page: tp.Page, TerraformPage: tp})
	})
	return sharedui.NewServer(opts.Port, mux, nil).SetPublic("/shared/", SharedHandler(opts))
}

func (s *server) render(w http.ResponseWriter, name string, p *page) {
	p.Page.Base = base
	p.Page.MetricsEnabled = s.opts.MetricsEnabled
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates[name].ExecuteTemplate(w, "layout", p); err != nil {
		s.opts.Log.Errorf("template execution failed for %s: %v", name, err)
	}
}

// account returns the account selected with ?account= (only known accounts
// are accepted) and the list of accounts for the selector.
func (s *server) account(r *http.Request) (string, []string) {
	accounts, _ := s.opts.Engine.Accounts()
	seen := map[string]bool{s.opts.AccountID: true}
	others := []string{}
	for _, a := range accounts {
		if !seen[a] {
			seen[a] = true
			others = append(others, a)
		}
	}
	sort.Strings(others)
	list := append([]string{s.opts.AccountID}, others...)
	if a := r.URL.Query().Get("account"); a != "" && seen[a] {
		return a, list
	}
	return s.opts.AccountID, list
}
