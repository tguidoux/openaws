// Package ui is the OpenFlags web dashboard, built on the shared openaws UI
// base (pkgs/v1/server/ui): layout, styles, credentials and metrics pages.
//
// Pages talk to the domain engine directly (no wire protocol) and record
// every change in the audit log with the "ui" actor.
package ui

import (
	"embed"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/prometheus/client_golang/prometheus"

	terraform "github.com/tguidoux/openaws/examples/flags/terraform"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/flags"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

//go:embed templates/*.html
var templateFS embed.FS

// base is the service identity rendered by the shared layout.
var base = sharedui.Base{
	ServiceName: "OpenFlags",
	NavLinks: []sharedui.NavLink{
		{Key: "apps", Href: "/", Text: "Applications"},
		{Key: "strategies", Href: "/strategies", Text: "Strategies"},
		{Key: "audit", Href: "/audit", Text: "Audit log"},
	},
}

// templates holds every page; "styles.html" is a partial included by the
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
	"pct": func(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) + "%" },
	"mul100": func(f *float64) string {
		if f == nil {
			return ""
		}
		return strconv.FormatFloat(*f*100, 'f', -1, 64)
	},
	"json": func(v any) string {
		return flags.MarshalJSONValue(v)
	},
	"stateClass": stateClass,
	"fmtTime": func(t *flags.Time) string {
		if t == nil {
			return "—"
		}
		return t.Local().Format("2006-01-02 15:04:05")
	},
	"add": func(a, b int) int { return a + b },
	"contains": func(list []string, s string) bool {
		for _, v := range list {
			if v == s {
				return true
			}
		}
		return false
	},
}

// Server is the OpenFlags web dashboard.
type Server = sharedui.Server

// NewServer creates the UI server on the given port.
func NewServer(port int, engine *flags.Engine, store credentials.CredentialStore, endpointURL, region, accountID string, metricsEnabled bool, log logger.LoggerInterface) *Server {
	h := &handler{engine: engine, log: log, endpoint: endpointURL, region: region, metricsEnabled: metricsEnabled}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", h.index)
	mux.HandleFunc("POST /apps", h.createApp)
	mux.HandleFunc("GET /apps/{app}", h.appPage)
	mux.HandleFunc("POST /apps/{app}/delete", h.deleteApp)
	mux.HandleFunc("POST /apps/{app}/environments", h.createEnv)
	mux.HandleFunc("POST /apps/{app}/environments/{env}/delete", h.deleteEnv)
	mux.HandleFunc("GET /apps/{app}/environments/{env}", h.envPage)
	mux.HandleFunc("POST /apps/{app}/environments/{env}/deployments/{n}/stop", h.stopDeployment)
	mux.HandleFunc("POST /apps/{app}/profiles", h.createProfile)
	mux.HandleFunc("GET /apps/{app}/profiles/{profile}", h.profilePage)
	mux.HandleFunc("POST /apps/{app}/profiles/{profile}/delete", h.deleteProfile)
	mux.HandleFunc("POST /apps/{app}/profiles/{profile}/flags", h.createFlag)
	mux.HandleFunc("POST /apps/{app}/profiles/{profile}/publish", h.publish)
	mux.HandleFunc("POST /apps/{app}/profiles/{profile}/content", h.saveFreeform)
	mux.HandleFunc("GET /apps/{app}/profiles/{profile}/versions", h.versionsPage)
	mux.HandleFunc("GET /apps/{app}/profiles/{profile}/flags/{flag}", h.flagPage)
	mux.HandleFunc("POST /apps/{app}/profiles/{profile}/flags/{flag}/toggle", h.toggleFlag)
	mux.HandleFunc("POST /apps/{app}/profiles/{profile}/flags/{flag}/settings", h.saveFlagSettings)
	mux.HandleFunc("POST /apps/{app}/profiles/{profile}/flags/{flag}/json", h.saveFlagJSON)
	mux.HandleFunc("POST /apps/{app}/profiles/{profile}/flags/{flag}/delete", h.deleteFlag)
	mux.HandleFunc("POST /apps/{app}/profiles/{profile}/flags/{flag}/rules", h.addRule)
	mux.HandleFunc("POST /apps/{app}/profiles/{profile}/flags/{flag}/rules/{index}/{action}", h.ruleAction)
	mux.HandleFunc("POST /apps/{app}/profiles/{profile}/flags/{flag}/evaluate", h.evaluateFlag)
	mux.HandleFunc("GET /apps/{app}/sdkkeys", h.sdkKeysPage)
	mux.HandleFunc("POST /apps/{app}/sdkkeys", h.createSDKKey)
	mux.HandleFunc("POST /apps/{app}/sdkkeys/{id}/delete", h.deleteSDKKey)
	mux.HandleFunc("POST /apps/{app}/sdkkeys/bulk", h.bulkDelete)
	mux.HandleFunc("POST /apps/bulk", h.bulkDelete)
	mux.HandleFunc("GET /strategies", h.strategiesPage)
	mux.HandleFunc("POST /strategies", h.createStrategy)
	mux.HandleFunc("POST /strategies/{id}/delete", h.deleteStrategy)
	mux.HandleFunc("POST /strategies/bulk", h.bulkDelete)
	mux.HandleFunc("GET /audit", h.auditPage)
	mux.HandleFunc("GET /api/apps/{app}/environments/{env}/deployments", h.apiDeployments)

	sharedui.NewCredentialHandler(store, log, endpointURL, region, accountID,
		func(w http.ResponseWriter, cp *sharedui.CredentialsPage) {
			h.render(w, "credentials.html", cp.Page, cp)
		}).RegisterRoutes(mux)
	sharedui.MetricRoutes(mux, metricsEnabled, prometheus.DefaultGatherer, "openflags_",
		func(w http.ResponseWriter, mp *sharedui.MetricPage) {
			h.render(w, "metrics.html", mp.Page, mp)
		})
	sharedui.TerraformRoutes(mux, sharedui.TerraformOptions{
		Service: "flags", EndpointURL: endpointURL, Region: region, Example: terraform.MainTF,
	}, func(w http.ResponseWriter, tp *sharedui.TerraformPage) {
		h.render(w, "terraform.html", tp.Page, tp)
	})
	return sharedui.NewServer(port, mux, nil)
}

// redirect sends the browser to path with a success or error flash message.
func redirect(w http.ResponseWriter, r *http.Request, path, success string, err error) {
	q := url.Values{}
	if err != nil {
		q.Set("error", flags.AsError(err).Message)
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

func stateClass(state string) string {
	switch state {
	case flags.DeploymentComplete, flags.EnvReadyForDeployment:
		return "badge-success"
	case flags.DeploymentDeploying, flags.DeploymentBaking:
		return "badge-warning"
	case flags.DeploymentRolledBack, flags.DeploymentReverted:
		return "badge-danger"
	}
	return "badge-standard"
}
