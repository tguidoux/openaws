// This file wires the shared SigV4 middleware (pkgs/v1/server/
// middleware) with OpenSQS's wire format and policy: SQS Query Protocol XML
// errors (HTTP 403), the legacy AWSAccessKeyId/AWSSecretAccessKey query auth
// used by awslocal, and the sqs service scope.
package main

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"

	"github.com/tguidoux/openaws/apps/go/sqs/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
	"github.com/tguidoux/openaws/pkgs/v1/sqs/queue/types"
)

// authErrorResponse is the XML error response for authentication failures.
type authErrorResponse struct {
	XMLName   xml.Name `xml:"ErrorResponse"`
	Type      string   `xml:"Type"`
	Code      string   `xml:"Code"`
	Message   string   `xml:"Message"`
	RequestID string   `xml:"RequestId"`
}

// writeAuthError writes an SQS-compatible XML error response for auth
// failures, matching the AWS Query Protocol error shape.
func writeAuthError(w http.ResponseWriter, code, message string) {
	resp := authErrorResponse{
		Type:      "Sender",
		Code:      code,
		Message:   message,
		RequestID: "00000000-0000-0000-0000-000000000000",
	}

	data, err := xml.MarshalIndent(resp, "", "  ")
	if err != nil {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprintf(w, "%s: %s", code, message)
		return
	}

	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(http.StatusForbidden)
	w.Write([]byte(xml.Header))
	w.Write(data)
}

// newAuthMiddleware builds the OpenSQS auth middleware from the shared
// package: SigV4 first (Authorization header), then the legacy query
// protocol fallback. Errors are written in the protocol of the request. If credStore is nil, auth is disabled (the middleware
// is a no-op). With OpenIAM (iam non-nil), access keys are authenticated by
// OpenIAM and every request is authorized against the caller's policies and
// the queue policy.
func newAuthMiddleware(credStore credentials.CredentialStore, region string, iam *iamauth.Enforcement, log logger.LoggerInterface) middleware.Middleware {
	opts := middleware.AuthOptions{
		CredStore:            credStore,
		Service:              "sqs",
		ExpectedRegion:       region,
		WriteError:           writeAuthError,
		AllowLegacyQueryAuth: true,
		Log:                  log,
	}
	iam.Apply(&opts)
	jsonOpts := opts
	jsonOpts.WriteError = writeJSONAuthError
	queryAuth, jsonAuth := middleware.Auth(opts), middleware.Auth(jsonOpts)
	return func(next http.Handler) http.Handler {
		queryNext, jsonNext := queryAuth(next), jsonAuth(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Errors use the wire protocol of the request (JSON or Query XML).
			if proto, _ := handlers.DetectProtocol(r); proto == handlers.JSONProtocol {
				jsonNext.ServeHTTP(w, r)
				return
			}
			queryNext.ServeHTTP(w, r)
		})
	}
}

// writeJSONAuthError writes an authentication failure in the SQS JSON
// protocol format (HTTP 403, "__type": "com.amazonaws.sqs#<Code>").
func writeJSONAuthError(w http.ResponseWriter, code, message string) {
	w.Header().Set("Content-Type", types.JSONContentType)
	w.Header().Set("X-Amzn-Query-Error", code+";Sender")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]string{"__type": "com.amazonaws.sqs#" + code, "message": message})
}
