package metrics

import (
	"crypto/tls"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/tguidoux/openaws/pkgs/v1/server/serverbase"
)

// Server is the Prometheus metrics HTTP server.
// It serves the /metrics endpoint for Prometheus scraping.
type Server struct {
	*serverbase.Server
}

// NewServer creates a new metrics server on the given port, exposing the
// default Prometheus registry at /metrics. If tlsCfg is non-nil, the server
// will use HTTPS.
func NewServer(port int, tlsCfg *tls.Config) *Server {
	return NewServerForRegistry(port, tlsCfg, promhttp.Handler())
}

// NewServerForRegistry creates a metrics server that scrapes a custom
// registry (useful in tests to avoid the default registry).
// handler should typically be promhttp.HandlerFor(reg, promhttp.HandlerOpts{}).
func NewServerForRegistry(port int, tlsCfg *tls.Config, handler http.Handler) *Server {
	mux := http.NewServeMux()
	mux.Handle("/metrics", handler)
	return &Server{
		Server: serverbase.New(port, mux, tlsCfg, 10*time.Second, 10*time.Second, 60*time.Second),
	}
}
