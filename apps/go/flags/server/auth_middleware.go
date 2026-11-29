package main

import (
	"context"
	"net/http"

	"github.com/tguidoux/openaws/apps/go/flags/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/flags"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// signingName is the SigV4 service name of both AppConfig and AppConfigData.
const signingName = "appconfig"

// writeAuthError writes an AppConfig (restJson1) error for auth failures.
func writeAuthError(w http.ResponseWriter, code, message string) {
	handlers.WriteError(w, http.StatusForbidden, code, message)
}

// newAuthMiddleware wires the shared SigV4 middleware (pkgs/v1/server/middleware)
// with the OpenFlags wire format: restJson1 errors, the "appconfig"
// credential scope and escaped-path signing (ARNs travel in URL paths).
// SDK payload endpoints are authenticated by SDK keys instead. With OpenIAM
// (iam enabled), access keys are authenticated by OpenIAM and every request
// is authorized as appconfig:<Action> on the AppConfig resource ARNs.
func newAuthMiddleware(credStore credentials.CredentialStore, region string, iam *iamauth.Enforcement, log logger.LoggerInterface) middleware.Middleware {
	opts := middleware.AuthOptions{
		CredStore:          credStore,
		Service:            signingName,
		ExpectedRegion:     region,
		ExemptPrefixes:     handlers.SDKKeyPrefixes,
		WriteError:         writeAuthError,
		StrictSigV4Checks:  true,
		EscapedPathSigning: true,
		WithCredential: func(ctx context.Context, cred *credentials.Credential) context.Context {
			return flags.WithActor(ctx, cred.AccessKeyID)
		},
		Log: log,
	}
	iam.Apply(&opts)
	return middleware.Auth(opts)
}
