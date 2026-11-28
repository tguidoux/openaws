package ui

import (
	"crypto/tls"
	"net/http"

	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

// Server is the OpenSSM web dashboard HTTP server. It serves server-side
// rendered HTML pages that call the domain services directly (not the SSM API),
// built on the shared openaws UI base (layout, static assets, security
// headers, CSRF protection, credentials and metrics pages).
type Server struct {
	*sharedui.Server
	log logger.LoggerInterface
}

// NewServer creates a new UI server on the given port.
// If tlsCfg is non-nil, the server will use HTTPS.
func NewServer(port int, deps Deps, log logger.LoggerInterface, tlsCfg *tls.Config) *Server {
	mux := http.NewServeMux()
	h := newHandler(deps, log)
	h.routes(mux)
	return &Server{
		Server: sharedui.NewServer(port, mux, tlsCfg),
		log:    log,
	}
}
