package ui

import (
	"crypto/tls"
	"net/http"

	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue"
	"github.com/prometheus/client_golang/prometheus"
)

// Server is the OpenSQS web dashboard HTTP server, built on the shared
// openaws UI base (layout, static assets, security headers, CSRF
// protection, credentials and metrics pages).
type Server struct {
	*sharedui.Server
	log logger.LoggerInterface
}

// NewServer creates a new UI server on the given port.
// The manager provides direct access to queue operations without
// going through the SQS wire protocol.
// credStore provides credential storage for the Credentials tab.
// metricsEnabled controls whether the metrics tab is shown.
// If tlsCfg is non-nil, the server will use HTTPS.
func NewServer(port int, manager *queue.QueueManager, credStore credentials.CredentialStore, log logger.LoggerInterface, metricsEnabled bool, tlsCfg *tls.Config) *Server {
	mux := http.NewServeMux()
	h := newHandler(manager, credStore, log, metricsEnabled)

	// HTML pages
	mux.HandleFunc("/", h.handleIndex)
	mux.HandleFunc("/queues/new", h.handleCreateQueueForm)
	mux.HandleFunc("/queues/create", h.handleCreateQueue)
	mux.HandleFunc("/queues/", h.handleQueueRoutes)
	mux.HandleFunc("/credentials", h.creds.List)
	mux.HandleFunc("/credentials/create", h.handleCreateCredential)
	mux.HandleFunc("/credentials/", h.handleCredentialRoutes)

	// JSON API endpoints for auto-refresh
	mux.HandleFunc("/api/queues", h.handleAPIQueues)
	mux.HandleFunc("/api/queues/", h.handleAPIQueueMessages)
	mux.HandleFunc("/api/credentials", h.creds.ListAPI)

	// Shared metrics pages (OpenSQS metrics use the opensqs_ prefix).
	sharedui.MetricRoutes(mux, metricsEnabled, prometheus.DefaultGatherer, "opensqs_",
		func(w http.ResponseWriter, mp *sharedui.MetricPage) {
			h.decorateSharedPage(mp.Page)
			h.renderTemplate(w, "metrics.html", mp)
		})

	return &Server{
		Server: sharedui.NewServer(port, mux, tlsCfg),
		log:    log,
	}
}
