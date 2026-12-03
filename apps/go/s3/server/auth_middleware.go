package main

import (
	"net/http"

	"github.com/tguidoux/openaws/apps/go/s3/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// writeAuthError writes an S3 XML error for auth failures (HTTP 403, or
// 400 for malformed requests, like AWS).
func writeAuthError(w http.ResponseWriter, code, message string) {
	handlers.WriteError(w, authErrorStatus(code), code, message, w.Header().Get("x-amz-request-id"))
}

// writeControlAuthError writes an S3 Control XML error for auth failures.
func writeControlAuthError(w http.ResponseWriter, code, message string) {
	handlers.WriteControlError(w, authErrorStatus(code), code, message, w.Header().Get("x-amz-request-id"))
}

func authErrorStatus(code string) int {
	status := http.StatusForbidden
	switch code {
	case "InvalidRequest", "InvalidArgument", "AuthorizationQueryParametersError", "IncompleteSignature", "XAmzContentSHA256Mismatch":
		status = http.StatusBadRequest
	case "ServiceUnavailable":
		status = http.StatusServiceUnavailable
	case "InternalError":
		status = http.StatusInternalServerError
	}
	return status
}

// newAuthMiddleware wires the shared SigV4 middleware (pkgs/v1/server/middleware)
// with the S3 wire format: XML errors, the "s3" credential scope, streamed
// (unbuffered) bodies with X-Amz-Content-Sha256 semantics (signed hash,
// UNSIGNED-PAYLOAD, aws-chunked) and presigned URLs. CORS preflight
// (OPTIONS) requests are not authenticated, like AWS. With OpenIAM (iam
// enabled), access keys are authenticated by OpenIAM and every request is
// authorized as s3:<Action> on the bucket/object ARNs (see
// iam_authorizer.go).
//
// S3 Control requests (/v20180820/, see handlers.IsControlRequest) are
// verified with the same credentials and "s3" scope (the SDKs sign their
// escaped path once, like S3: the s3control endpoint rules disable double
// encoding) and they get S3 Control error documents.
//
// anonymous, when non-nil, serves unsigned S3 requests (no Authorization
// header, presigned parameters or security token) as the anonymous
// principal (see anonymousAuthorizer); without it they are rejected. Signed
// requests and S3 Control requests are not affected.
func newAuthMiddleware(credStore credentials.CredentialStore, region string, iam *iamauth.Enforcement, anonymous func(*http.Request) (*http.Request, error), log logger.LoggerInterface) middleware.Middleware {
	opts := middleware.AuthOptions{
		CredStore:          credStore,
		Service:            "s3",
		ExpectedRegion:     region,
		WriteError:         writeAuthError,
		StreamingBody:      true,
		AllowPresignedURLs: true,
		Log:                log,
	}
	iam.Apply(&opts)
	controlOpts := opts
	opts.Anonymous = anonymous
	controlOpts.AllowPresignedURLs = false
	controlOpts.WriteError = writeControlAuthError
	auth, controlAuth := middleware.Auth(opts), middleware.Auth(controlOpts)
	return func(next http.Handler) http.Handler {
		authed, controlAuthed := auth(next), controlAuth(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodOptions {
				next.ServeHTTP(w, r)
				return
			}
			if handlers.IsControlRequest(r) {
				controlAuthed.ServeHTTP(w, r)
				return
			}
			authed.ServeHTTP(w, r)
		})
	}
}
