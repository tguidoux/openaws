package main

import (
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/handlers"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/promapi"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/protocol"
)

// router dispatches API port requests: CloudWatch API calls (Query, JSON 1.0,
// RPCv2 CBOR) go through SigV4; intake and Prometheus routes use their own
// authentication (API keys), so they bypass SigV4.
type router struct {
	cloudwatch http.Handler // SigV4-protected CloudWatch API
	intakes    *http.ServeMux
	prom       http.Handler
}

func (rt *router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := protocol.Detect(r); ok {
		rt.cloudwatch.ServeHTTP(w, r)
		return
	}
	if rt.prom != nil && promapi.IsPromAPIPath(r.URL.Path) && !isDatadogSeries(r) {
		rt.prom.ServeHTTP(w, r)
		return
	}
	if h, pattern := rt.intakes.Handler(r); pattern != "" {
		h.ServeHTTP(w, r)
		return
	}
	if r.URL.Path == "/" && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("OpenCloudWatch: CloudWatch API (" + strings.Join(handlers.Actions(), ", ") + "), Datadog, OTLP and Prometheus intakes.\n"))
		return
	}
	// Anything else is answered as a CloudWatch Query error.
	rt.cloudwatch.ServeHTTP(w, r)
}

// isDatadogSeries reports whether a request to /api/v1/series is a Datadog
// metric submission (POST with a JSON body or a Datadog API key) rather than
// a Prometheus series lookup (GET, or POST with a form-encoded body).
func isDatadogSeries(r *http.Request) bool {
	if r.Method != http.MethodPost || r.URL.Path != "/api/v1/series" {
		return false
	}
	if r.Header.Get("DD-API-KEY") != "" || r.URL.Query().Get("api_key") != "" {
		return true
	}
	return !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded")
}
