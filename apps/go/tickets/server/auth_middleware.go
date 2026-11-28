package main

import (
	"encoding/json"
	"net/http"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// writeAuthError writes an AWS JSON 1.1 error response for auth failures.
func writeAuthError(w http.ResponseWriter, code, message string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.Header().Set("X-Amzn-ErrorType", code)
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": message})
}

// newAuthMiddleware wires the shared SigV4 middleware (pkgs/v1/server/middleware)
// with the OpenTickets wire format: AWS JSON 1.1 errors and the "tickets"
// credential scope. See docs/server-components.md for the available options.
func newAuthMiddleware(credStore credentials.CredentialStore, region string, log logger.LoggerInterface) middleware.Middleware {
	return middleware.Auth(middleware.AuthOptions{
		CredStore:         credStore,
		Service:           "tickets",
		ExpectedRegion:    region,
		WriteError:        writeAuthError,
		StrictSigV4Checks: true,
		Log:               log,
	})
}
