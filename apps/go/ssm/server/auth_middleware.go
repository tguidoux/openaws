// This file wires the shared SigV4 middleware (pkgs/v1/server/
// middleware) with OpenSSM's wire format and policy: AWS JSON 1.1 error
// responses, strict request checks, the ssm service scope, and the agent /
// Session Manager endpoints that authenticate by other means.
package main

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/types"
)

// exemptPrefixes are paths authenticated by other means (agent bearer
// tokens, Session Manager data-channel tokens) rather than SigV4.
var exemptPrefixes = []string{"/agent/", "/v1/data-channel/"}

// IsExemptPath reports whether path skips SigV4 verification. Handlers that
// serve SigV4-protected APIs must refuse exempt paths so that unmatched routes
// under these prefixes cannot reach them unauthenticated.
func IsExemptPath(path string) bool {
	return middleware.IsExemptPath(path, exemptPrefixes)
}

// authErrorResponse is the AWS JSON 1.1 error response for authentication failures.
type authErrorResponse struct {
	Type    string `json:"__type"`
	Message string `json:"message"`
}

// writeAuthError writes an AWS JSON 1.1 error response for auth failures.
func writeAuthError(w http.ResponseWriter, code, message string) {
	data, _ := json.Marshal(authErrorResponse{Type: code, Message: message})
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.Header().Set("X-Amzn-ErrorType", code)
	w.WriteHeader(http.StatusBadRequest)
	w.Write(data)
}

// newAuthMiddleware builds the OpenSSM SigV4 auth middleware from the shared
// package. If credStore is nil, auth is disabled (the middleware is a no-op).
// With OpenIAM (iam non-nil), access keys are authenticated by OpenIAM and
// every request is authorized against the caller's policies.
func newAuthMiddleware(credStore credentials.CredentialStore, region string, iam *iamauth.Enforcement, log logger.LoggerInterface) middleware.Middleware {
	opts := middleware.AuthOptions{
		CredStore:         credStore,
		Service:           "ssm",
		ExpectedRegion:    region,
		ExemptPrefixes:    exemptPrefixes,
		WriteError:        writeAuthError,
		StrictSigV4Checks: true,
		WithCredential: func(ctx context.Context, cred *credentials.Credential) context.Context {
			caller := types.Caller{AccessKeyID: cred.AccessKeyID, Name: cred.Label}
			if caller.Name == "" {
				caller.Name = cred.AccessKeyID
			}
			return types.WithCaller(ctx, caller)
		},
		Log: log,
	}
	iam.Apply(&opts)
	return middleware.Auth(opts)
}
