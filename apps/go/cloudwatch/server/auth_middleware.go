package main

import (
	"net/http"

	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/handlers"
	"github.com/tguidoux/openaws/apps/go/cloudwatch/server/protocol"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// writeAuthError writes an authentication failure in the protocol of the
// request (Query XML, JSON 1.0 or RPCv2 CBOR) with HTTP 403, like CloudWatch.
func writeAuthError(w http.ResponseWriter, r *http.Request, code, message string) {
	kind, _, ok := protocol.Detect(r)
	if !ok {
		kind = protocol.Query
	}
	protocol.WriteError(w, kind, id.NewUUID(), &protocol.Error{Code: code, Message: message, Status: http.StatusForbidden, Sender: true})
}

// newAuthMiddleware wires the shared SigV4 middleware (pkgs/v1/server/middleware)
// for the CloudWatch API: credential scope service "monitoring" (the CloudWatch
// signing name), errors in the request's wire protocol, and the caller's account
// stored in the request context (metrics are partitioned by account). With
// OpenIAM (iam enabled), access keys are authenticated by OpenIAM and every
// request is authorized as cloudwatch:<Action>.
func newAuthMiddleware(credStore credentials.CredentialStore, region string, iam *iamauth.Enforcement, log logger.LoggerInterface) middleware.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			opts := middleware.AuthOptions{
				CredStore:      credStore,
				Service:        "monitoring",
				ExpectedRegion: region,
				WriteError: func(w http.ResponseWriter, code, message string) {
					writeAuthError(w, r, code, message)
				},
				StrictSigV4Checks: true,
				WithCredential:    handlers.WithAccount,
				Log:               log,
			}
			iam.Apply(&opts)
			middleware.Auth(opts)(next).ServeHTTP(w, r)
		})
	}
}
