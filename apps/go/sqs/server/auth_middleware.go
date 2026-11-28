// Package authconfig wires the shared SigV4 middleware (pkgs/v1/server/
// middleware) with OpenSQS's wire format and policy: SQS Query Protocol XML
// errors (HTTP 403), the legacy AWSAccessKeyId/AWSSecretAccessKey query auth
// used by awslocal, and the sqs service scope.
package main

import (
	"encoding/xml"
	"fmt"
	"net/http"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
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
// protocol fallback. If credStore is nil, auth is disabled (the middleware
// is a no-op).
func newAuthMiddleware(credStore credentials.CredentialStore, region string, log logger.LoggerInterface) middleware.Middleware {
	return middleware.Auth(middleware.AuthOptions{
		CredStore:            credStore,
		Service:              "sqs",
		ExpectedRegion:       region,
		WriteError:           writeAuthError,
		AllowLegacyQueryAuth: true,
		Log:                  log,
	})
}
