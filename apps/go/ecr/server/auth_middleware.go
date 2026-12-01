package main

import (
	"encoding/json"
	"net/http"

	"github.com/tguidoux/openaws/apps/go/ecr/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// signingName is the SigV4 service name of the ECR API.
const signingName = "ecr"

// writeAuthError writes an ECR (AWS JSON 1.1) error for auth failures.
func writeAuthError(w http.ResponseWriter, code, message string) {
	handlers.WriteError(w, http.StatusBadRequest, code, message)
}

// newAuthMiddleware wires the shared SigV4 middleware (pkgs/v1/server/middleware)
// with the OpenECR wire format: AWS JSON 1.1 errors and the "ecr"
// credential scope. The OCI Distribution endpoint (/v2/) is exempt from
// SigV4: it is authenticated by the ECR authorization token
// (GetAuthorizationToken, bound to the caller's access key through
// WithCredential) and authorized per request (registry_auth.go). With
// OpenIAM (iam enabled), access keys are authenticated by OpenIAM and every
// request is authorized as ecr:<Action> on the repository ARNs (see
// iam_authorizer.go).
func newAuthMiddleware(credStore credentials.CredentialStore, region string, iam *iamauth.Enforcement, log logger.LoggerInterface) middleware.Middleware {
	opts := middleware.AuthOptions{
		CredStore:         credStore,
		Service:           signingName,
		ExpectedRegion:    region,
		ExemptPrefixes:    []string{handlers.RegistryPrefix},
		WriteError:        writeAuthError,
		StrictSigV4Checks: true,
		WithCredential:    handlers.WithCredential,
		Log:               log,
	}
	iam.Apply(&opts)
	return middleware.Auth(opts)
}

// writeRegistryAuthError writes an OCI Distribution error for registry auth
// failures (the /v2/ endpoint).
func writeRegistryAuthError(w http.ResponseWriter, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("WWW-Authenticate", `Basic realm="ecr"`)
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]string{
		{"code": code, "message": message},
	}})
}
