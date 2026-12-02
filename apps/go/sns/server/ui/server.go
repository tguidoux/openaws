// Package ui is the OpenSNS web dashboard, built on the shared openaws UI
// base (pkgs/v1/server/ui): layout, styles, credentials and metrics pages.
// Pages talk to the domain engine directly (no wire protocol): topics and
// subscriptions, mobile push applications and their devices, app keys for
// Flutter/mobile self-registration, a "send test notification" form, the
// delivery log and the FAKE platform test inbox.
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

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/sns"
	"github.com/tguidoux/openaws/pkgs/v1/sns/delivery"
)

//go:embed templates/*.html
var templateFS embed.FS

// base is the service identity rendered by the shared layout.
var base = sharedui.Base{
	ServiceName: "OpenSNS",
	NavLinks: []sharedui.NavLink{
		{Key: "topics", Href: "/", Text: "Topics"},
		{Key: "subscriptions", Href: "/subscriptions", Text: "Subscriptions"},
		{Key: "mobile", Href: "/mobile", Text: "Mobile push"},
		{Key: "appkeys", Href: "/appkeys", Text: "App keys"},
		{Key: "send", Href: "/send", Text: "Send test"},
		{Key: "deliveries", Href: "/deliveries", Text: "Delivery log"},
		{Key: "inbox", Href: "/inbox", Text: "Test inbox"},
		{Key: "sms", Href: "/sms", Text: "SMS"},
	},
}

var templates = parseTemplates()

func parseTemplates() map[string]*template.Template {
	partial := mustRead("templates/partials.html")
	pages := map[string]string{
		"credentials.html": sharedui.CredentialsTemplate(),
		"metrics.html":     sharedui.MetricsTemplate(),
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
	"fmtTime": func(t time.Time) string {
		if t.IsZero() {
			return "—"
		}
		return t.Local().Format("2006-01-02 15:04:05")
	},
	"statusClass": func(s string) string {
		switch s {
		case sns.StatusSuccess:
			return "badge-success"
		case sns.StatusPending, sns.StatusRetrying:
			return "badge-warning"
		case sns.StatusFailed, sns.StatusDLQ:
			return "badge-danger"
		}
		return "badge-standard"
	},
	"short": func(s string, n int) string {
		if len(s) <= n {
			return s
		}
		return s[:n] + "…"
	},
	// target shortens ARNs to their last part; URLs, emails and phone
	// numbers are shown as is.
	"target": func(t string) string {
		if strings.HasPrefix(t, "arn:") {
			if i := strings.LastIndexAny(t, ":/"); i >= 0 {
				return t[i+1:]
			}
		}
		return t
	},
	"lastPart": func(arn string) string {
		if i := strings.LastIndexAny(arn, ":/"); i >= 0 {
			return arn[i+1:]
		}
		return arn
	},
}

// Server is the OpenSNS web dashboard.
type Server = sharedui.Server

type handler struct {
	engine         *sns.Engine
	fake           *delivery.Fake
	log            logger.LoggerInterface
	endpoint       string
	region         string
	metricsEnabled bool
}

// NewServer creates the UI server on the given port. fake is the FAKE
// platform provider (nil when disabled): its captured notifications are
// shown on the Test inbox page.
func NewServer(port int, engine *sns.Engine, fake *delivery.Fake, store credentials.CredentialStore, endpointURL, region, accountID string, metricsEnabled bool, log logger.LoggerInterface) *Server {
	h := &handler{engine: engine, fake: fake, log: log, endpoint: endpointURL, region: region, metricsEnabled: metricsEnabled}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", h.topicsPage)
	mux.HandleFunc("POST /topics", h.createTopic)
	mux.HandleFunc("GET /topics/{name}", h.topicPage)
	mux.HandleFunc("POST /topics/{name}/delete", h.deleteTopic)
	mux.HandleFunc("POST /topics/{name}/attributes", h.setTopicAttribute)
	mux.HandleFunc("POST /topics/{name}/subscriptions", h.subscribe)
	mux.HandleFunc("POST /topics/{name}/publish", h.publishTopic)
	mux.HandleFunc("GET /subscriptions", h.subscriptionsPage)
	mux.HandleFunc("GET /subscriptions/view", h.subscriptionPage)
	mux.HandleFunc("POST /subscriptions/delete", h.unsubscribe)
	mux.HandleFunc("POST /subscriptions/attributes", h.setSubscriptionAttribute)
	mux.HandleFunc("POST /subscriptions/resend", h.resendConfirmation)
	mux.HandleFunc("GET /mobile", h.mobilePage)
	mux.HandleFunc("POST /mobile/apps", h.createApp)
	mux.HandleFunc("POST /mobile/vapid", h.generateVAPID)
	mux.HandleFunc("GET /mobile/apps/{platform}/{name}", h.appPage)
	mux.HandleFunc("POST /mobile/apps/{platform}/{name}/delete", h.deleteApp)
	mux.HandleFunc("POST /mobile/apps/{platform}/{name}/attributes", h.setAppAttributes)
	mux.HandleFunc("POST /mobile/apps/{platform}/{name}/endpoints", h.createEndpoint)
	mux.HandleFunc("POST /mobile/endpoints/delete", h.deleteEndpoint)
	mux.HandleFunc("POST /mobile/endpoints/toggle", h.toggleEndpoint)
	mux.HandleFunc("GET /users", h.userPage)
	mux.HandleFunc("GET /appkeys", h.appKeysPage)
	mux.HandleFunc("POST /appkeys", h.createAppKey)
	mux.HandleFunc("POST /appkeys/{id}/delete", h.deleteAppKey)
	mux.HandleFunc("POST /appkeys/{id}/usertoken", h.mintUserToken)
	mux.HandleFunc("GET /send", h.sendPage)
	mux.HandleFunc("POST /send", h.send)
	mux.HandleFunc("GET /deliveries", h.deliveriesPage)
	mux.HandleFunc("GET /inbox", h.inboxPage)
	mux.HandleFunc("POST /inbox/clear", h.clearInbox)
	mux.HandleFunc("GET /sms", h.smsPage)
	mux.HandleFunc("POST /sms/optout", h.optOut)
	mux.HandleFunc("POST /sms/optin", h.optIn)
	mux.HandleFunc("POST /sms/attributes", h.setSMSAttributes)

	sharedui.NewCredentialHandler(store, log, endpointURL, region, accountID,
		func(w http.ResponseWriter, cp *sharedui.CredentialsPage) {
			h.render(w, "credentials.html", cp.Page, cp)
		}).RegisterRoutes(mux)
	sharedui.MetricRoutes(mux, metricsEnabled, prometheus.DefaultGatherer, "opensns_",
		func(w http.ResponseWriter, mp *sharedui.MetricPage) {
			h.render(w, "metrics.html", mp.Page, mp)
		})
	return sharedui.NewServer(port, mux, nil)
}

type view struct {
	*sharedui.Page
	*sharedui.CredentialsPage
	*sharedui.MetricPage
	V any
}

func (h *handler) render(w http.ResponseWriter, name string, p *sharedui.Page, data any) {
	p.Base = base
	p.MetricsEnabled = h.metricsEnabled
	v := &view{Page: p, V: data}
	switch d := data.(type) {
	case *sharedui.CredentialsPage:
		v.CredentialsPage = d
	case *sharedui.MetricPage:
		v.MetricPage = d
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates[name].ExecuteTemplate(w, "layout", v); err != nil {
		h.log.Errorf("template execution failed for %s: %v", name, err)
	}
}

func page(r *http.Request, title, nav string) *sharedui.Page {
	return &sharedui.Page{Title: title, Nav: nav, Error: r.URL.Query().Get("error"), Success: r.URL.Query().Get("success")}
}

func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	e := sns.AsError(err)
	status := e.Status
	if status < 400 {
		status = http.StatusInternalServerError
	}
	w.WriteHeader(status)
	h.render(w, "error.html", page(r, "Error", "topics"), e.Message)
}

// redirect sends the browser to path with a success or error flash message.
func redirect(w http.ResponseWriter, r *http.Request, path, success string, err error) {
	q := url.Values{}
	if err != nil {
		q.Set("error", sns.AsError(err).Message)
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

func (h *handler) cliEnv() string {
	return "export AWS_ENDPOINT_URL=\"" + h.endpoint + "\"\nexport AWS_DEFAULT_REGION=\"" + h.region +
		"\"\n# + AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY from the Credentials page"
}
