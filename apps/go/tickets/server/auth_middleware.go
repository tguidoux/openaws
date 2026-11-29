package main

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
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
// With OpenIAM (iam enabled), access keys are authenticated by OpenIAM and
// every request is authorized as tickets:<Action> on the resource ARN.
func newAuthMiddleware(credStore credentials.CredentialStore, region string, iam *iamauth.Enforcement, log logger.LoggerInterface) middleware.Middleware {
	opts := middleware.AuthOptions{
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
	}
	iam.Apply(&opts)
	return middleware.Auth(opts)
}
