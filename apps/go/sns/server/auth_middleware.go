package main

import (
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/apps/go/sns/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
	"github.com/tguidoux/openaws/pkgs/v1/sns"
)

// newAuthMiddleware wires the shared SigV4 middleware (pkgs/v1/server/middleware)
// with the OpenSNS wire formats (Query protocol XML errors, JSON errors for
// JSON 1.0 and extension requests) and the "sns" credential scope. The device
// API is authenticated by app keys, the signing certificate is public, and
// the SubscribeURL / UnsubscribeURL links sent to subscribers are authorized
// by their token or signature, like AWS. With OpenIAM (iam enabled), access
// keys are authenticated by OpenIAM and every request is authorized as
// "sns:<Action>" (see iam_authorizer.go).
func newAuthMiddleware(credStore credentials.CredentialStore, region string, iam *iamauth.Enforcement, log logger.LoggerInterface) middleware.Middleware {
	build := func(writeError func(w http.ResponseWriter, code, message string)) middleware.Middleware {
		opts := middleware.AuthOptions{
			CredStore:         credStore,
			Service:           "sns",
			ExpectedRegion:    region,
			ExemptPrefixes:    []string{handlers.DevicePrefix, sns.SigningCertPath},
			WriteError:        writeError,
			StrictSigV4Checks: true,
			Log:               log,
		}
		iam.Apply(&opts)
		return middleware.Auth(opts)
	}
	query := build(func(w http.ResponseWriter, code, message string) {
		handlers.WriteXMLError(w, "", authStatus(code), code, message)
	})
	jsonProtocol := build(func(w http.ResponseWriter, code, message string) {
		handlers.WriteJSONError(w, "", authStatus(code), code, message)
	})
	extension := build(func(w http.ResponseWriter, code, message string) {
		handlers.WriteExtError(w, authStatus(code), code, message)
	})
	return func(next http.Handler) http.Handler {
		q, j, x := query(next), jsonProtocol(next), extension(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case handlers.IsPublicLink(r):
				next.ServeHTTP(w, r)
			case strings.HasPrefix(r.URL.Path, handlers.ExtensionPrefix):
				x.ServeHTTP(w, r)
			case r.Header.Get("X-Amz-Target") != "":
				j.ServeHTTP(w, r)
			default:
				q.ServeHTTP(w, r)
			}
		})
	}
}

func authStatus(code string) int {
	if code == "ServiceUnavailable" {
		return http.StatusServiceUnavailable
	}
	return http.StatusForbidden
}
