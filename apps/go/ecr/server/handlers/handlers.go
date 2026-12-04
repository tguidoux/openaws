// Package handlers implements the OpenECR API:
//
//   - the AWS ECR control plane (AWS JSON 1.1: the action is selected by
//     the X-Amz-Target header, the parameters come from a JSON body), so
//     `aws ecr ...` and the AWS SDKs work unchanged against a custom
//     endpoint;
//   - the OCI Distribution API under /v2/ (docker login / push / pull),
//     authenticated by the ECR authorization token.
//
// Health, metrics, auth and the web UI come from the shared openaws server
// components (pkgs/v1/server).
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
)

const (
	// TargetHeader carries the action name (AWS JSON 1.1).
	TargetHeader = "X-Amz-Target"
	// JSONContentType is the AWS JSON 1.1 content type.
	JSONContentType = "application/x-amz-json-1.1"
	// TargetPrefix is the prefix of every X-Amz-Target value.
	TargetPrefix = "AmazonEC2ContainerRegistry_V20150921."
	// RegistryPrefix is the path prefix of the OCI Distribution endpoint,
	// exempt from SigV4 (authenticated by the ECR authorization token).
	RegistryPrefix = "/v2/"
)

// maxRequestBodySize bounds JSON API request bodies (manifests travel in
// PutImage; 4 MiB is generous).
const maxRequestBodySize = 4 << 20

// apiReadTimeout bounds reading an AWS JSON API request body.
const apiReadTimeout = 30 * time.Second

// ErrorBody is the AWS JSON 1.1 error shape.
type ErrorBody struct {
	Type    string `json:"__type"`
	Message string `json:"message"`
}

// APIError is an error carrying an AWS error code and HTTP status.
type APIError struct {
	Code    string
	Message string
	Status  int
}

func (e *APIError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// Response is a successful action response.
type Response struct {
	RequestID string
	Body      any
}

// Options configures a Handler.
type Options struct {
	// Upstreams are the pull-through upstream registry clients, keyed by
	// the rule's ECR repository prefix.
	Upstreams map[string]ecr.UpstreamRegistry
	// RegistryAuth resolves and authorizes the caller of /v2/ requests from
	// its authorization token. Nil accepts any valid token (authentication
	// disabled).
	RegistryAuth RegistryAuthenticator
	// KeyAuth, when set, lets /v2/ clients authenticate with HTTP Basic
	// "<AccessKeyId>:<secret>" (plus the X-Amz-Security-Token header for
	// temporary credentials) besides the ECR authorization token.
	KeyAuth KeyAuthenticator
	// CreateOnPush creates a missing repository on the first push to it
	// (authorized as ecr:CreateRepository), like ECR's create-on-push.
	CreateOnPush bool
}

// KeyAuthenticator checks an access key and its secret, with the session
// token of temporary credentials ("" for long-term keys): OpenIAM, or the
// local credential store (long-term keys only) without it.
type KeyAuthenticator interface {
	AuthenticateKey(ctx context.Context, accessKeyID, secret, sessionToken string) error
}

// Handler serves the OpenECR API.
type Handler struct {
	engine *ecr.Engine
	log    logger.LoggerInterface
	mux    *http.ServeMux
	opts   Options
}

// NewHandler creates the API handler.
func NewHandler(engine *ecr.Engine, log logger.LoggerInterface, opts Options) *Handler {
	h := &Handler{engine: engine, log: log, mux: http.NewServeMux(), opts: opts}
	h.mux.HandleFunc("/", h.handleAPI)
	h.mux.HandleFunc(RegistryPrefix+"token", h.handleRegistryToken)
	h.mux.HandleFunc(RegistryPrefix+"_catalog", h.handleCatalog)
	h.mux.HandleFunc(RegistryPrefix+"{name...}", h.handleRegistry)
	return h
}

// handleRegistryBase serves GET /v2/ (the Docker version check). It is
// dispatched from handleRegistry (the wildcard pattern "/v2/{name...}"
// matches "/v2/" too, so it cannot be registered separately).
func (h *Handler) handleRegistryBase(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.registryCaller(w, r); !ok {
		return
	}
	w.Header().Set("Docker-Distribution-API-Version", "registry/2.0")
	w.WriteHeader(http.StatusOK)
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Amzn-RequestId", id.NewUUID())
	h.mux.ServeHTTP(w, r)
}

// handleAPI dispatches AWS JSON 1.1 actions.
func (h *Handler) handleAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "UnknownOperationException",
			"Unsupported method %s: use POST", r.Method)
		return
	}
	action := ExtractAction(r.Header.Get(TargetHeader))
	if action == "" {
		writeJSONError(w, http.StatusBadRequest, "UnknownOperationException",
			"Missing or invalid %s header", TargetHeader)
		return
	}
	// The server has no global read deadline (blob uploads stream for minutes), so the small
	// JSON API bodies get their own: a client trickling bytes cannot hold the request open.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(apiReadTimeout))
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBodySize))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "InternalError", "failed to read request body")
		return
	}
	fn, ok := actions[action]
	if !ok {
		observeRequest(action, "unknown")
		writeJSONError(w, http.StatusBadRequest, "UnknownOperationException",
			"The requested operation %q is not implemented by OpenECR", action)
		return
	}
	ctx := withSessionToken(r.Context(), r.Header.Get("X-Amz-Security-Token"))
	out, apiErr := fn(h, ctx, body)
	if apiErr != nil {
		observeRequest(action, "error")
		if apiErr.Status >= 500 {
			h.log.Errorf("%s failed: %v", action, apiErr)
		}
		writeJSONError(w, apiErr.Status, apiErr.Code, "%s", apiErr.Message)
		return
	}
	observeRequest(action, "success")
	w.Header().Set("Content-Type", JSONContentType)
	w.Header().Set("X-Amzn-RequestId", id.NewUUID())
	w.WriteHeader(http.StatusOK)
	if out != nil {
		_ = json.NewEncoder(w).Encode(out)
	}
}

// actionFunc handles one API action.
type actionFunc func(h *Handler, ctx context.Context, body []byte) (any, *APIError)

// actions maps every implemented action name to its handler. It is filled
// by the init functions of the actions_*.go files.
var actions = map[string]actionFunc{}

// register adds an action to the dispatch table.
func register(action string, fn actionFunc) {
	actions[action] = fn
}

// ExtractAction extracts the action name from an X-Amz-Target value
// (e.g. "AmazonEC2ContainerRegistry_V20150921.ListImages" -> "ListImages").
// It returns "" when the header is missing or not prefixed with the service
// target prefix.
func ExtractAction(target string) string {
	if len(target) <= len(TargetPrefix) || target[:len(TargetPrefix)] != TargetPrefix {
		return ""
	}
	return target[len(TargetPrefix):]
}

// writeJSONError writes an AWS JSON 1.1 error response.
func writeJSONError(w http.ResponseWriter, status int, code, format string, args ...any) {
	w.Header().Set("Content-Type", JSONContentType)
	w.Header().Set("X-Amz-ErrorType", code)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(ErrorBody{Type: code, Message: fmt.Sprintf(format, args...)})
}

// WriteError writes err in the AWS JSON 1.1 error format (used by the auth
// middleware).
func WriteError(w http.ResponseWriter, status int, code, message string) {
	writeJSONError(w, status, code, "%s", message)
}

// toAPIError converts a domain error to an APIError.
func toAPIError(err error) *APIError {
	if ae, ok := err.(*APIError); ok {
		return ae
	}
	fe := ecr.AsError(err)
	status := fe.Status
	if status == 0 {
		status = 400
	}
	return &APIError{Code: fe.Code, Message: fe.Message, Status: status}
}

// decode decodes an optional JSON body into out.
func decode(body []byte, out any) *APIError {
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return &APIError{Code: "InvalidParameterException", Message: "Invalid JSON body: " + err.Error(), Status: 400}
	}
	return nil
}

// apiErr wraps a domain error for the dispatch table.
func apiErr(err error) *APIError {
	if err == nil {
		return nil
	}
	return toAPIError(err)
}
