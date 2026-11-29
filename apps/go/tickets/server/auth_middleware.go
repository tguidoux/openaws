package main

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// writeAuthError writes an AWS JSON 1.1 error response for auth failures.
func writeAuthError(w http.ResponseWriter, code, message string) {
	w.Header().Set("Content-Type", types.JSONContentType)
	w.Header().Set("X-Amzn-ErrorType", code)
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": code, "message": message})
}

// newAuthMiddleware wires the shared SigV4 middleware (pkgs/v1/server/middleware)
// with the OpenTickets wire format: AWS JSON 1.1 errors and the "tickets"
// credential scope. The verified access key is attached to the request
// context so the engine can act as the member linked to it (Member.Principal).
func newAuthMiddleware(credStore credentials.CredentialStore, region string, log logger.LoggerInterface) middleware.Middleware {
	return middleware.Auth(middleware.AuthOptions{
		CredStore:         credStore,
		Service:           types.ServiceName,
		ExpectedRegion:    region,
		WriteError:        writeAuthError,
		StrictSigV4Checks: true,
		WithCredential: func(ctx context.Context, cred *credentials.Credential) context.Context {
			name := cred.Label
			if name == "" {
				name = cred.AccessKeyID
			}
			return types.WithCaller(ctx, types.Caller{AccessKeyID: cred.AccessKeyID, Name: name})
		},
		Log: log,
	})
}
