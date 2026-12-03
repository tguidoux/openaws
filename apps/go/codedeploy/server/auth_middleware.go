package main

import (
	"context"
	"net/http"

	"github.com/tguidoux/openaws/apps/go/codedeploy/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// writeAuthError writes an auth failure (HTTP 400) in the request's protocol
// (AWS JSON 1.1 or RPCv2 CBOR).
func writeAuthError(w http.ResponseWriter, code, message string) {
	handlers.WriteError(w, http.StatusBadRequest, code, message)
}

// newAuthMiddleware wires the shared SigV4 middleware (pkgs/v1/server/middleware)
// with the OpenCodeDeploy wire format: AWS JSON 1.1 errors and the "codedeploy"
// credential scope. With OpenIAM (iam enabled), access keys are authenticated
// by OpenIAM and every request is authorized as "codedeploy:<Action>" (see
// iam_authorizer.go). See docs/server-components.md for the available options.
func newAuthMiddleware(credStore credentials.CredentialStore, region string, iam *iamauth.Enforcement, log logger.LoggerInterface) middleware.Middleware {
	opts := middleware.AuthOptions{
		CredStore:         credStore,
		Service:           "codedeploy",
		ExpectedRegion:    region,
		WriteError:        writeAuthError,
		StrictSigV4Checks: true,
		// The caller is recorded on deployments (createdBy, approvedBy).
		WithCredential: func(ctx context.Context, cred *credentials.Credential) context.Context {
			name := cred.AccessKeyID
			if cred.Label != "" {
				name += " (" + cred.Label + ")"
			}
			return handlers.WithCaller(ctx, name)
		},
		Log: log,
	}
	iam.Apply(&opts)
	return middleware.Auth(opts)
}
