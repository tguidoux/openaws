// Package handlers implements the OpenFlags API on top of the domain engine
// (pkgs/v1/flags):
//
//   - the AWS AppConfig control plane and the AppConfigData data plane
//     (restJson1 protocol: the operation is selected by method + path, so
//     `aws appconfig ...`, `aws appconfigdata ...` and the AWS SDKs work
//     unchanged against a custom endpoint);
//   - the OpenFlags extension API under /openflags/v1/ (flag management,
//     server-side evaluation, SDK payloads, version diffs, audit log).
//
// Health, metrics, auth and the web UI come from the shared openaws server
// components (pkgs/v1/server).
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/flags"
)

// maxRequestBodySize bounds request bodies: hosted configuration versions
// can be up to 2 MB.
const maxRequestBodySize = flags.MaxContentSize + 64<<10

// ExtensionPrefix is the path prefix of the OpenFlags extension API.
const ExtensionPrefix = "/openflags/v1/"

// SDKPrefix is the path prefix of the unauthenticated SDK payload endpoint
// (authenticated by SDK keys, so it is exempt from SigV4).
const SDKPrefix = ExtensionPrefix + "sdk/"

// GrowthBookPrefix is the path GrowthBook SDKs fetch features from
// ({apiHost}/api/features/{clientKey}); an alias of SDKPrefix, also exempt
// from SigV4.
const GrowthBookPrefix = "/api/features/"

// SDKKeyPrefixes are the SDK-key authenticated path prefixes.
var SDKKeyPrefixes = []string{SDKPrefix, GrowthBookPrefix}

// Handler serves the OpenFlags API.
type Handler struct {
	engine *flags.Engine
	log    logger.LoggerInterface
	mux    *http.ServeMux
	// corsOrigins are the origins allowed to read the SDK endpoint ("*" = any).
	corsOrigins []string
}

// Options configures a Handler.
type Options struct {
	// CORSAllowedOrigins are the browser origins allowed to fetch SDK
	// payloads. Empty means "*".
	CORSAllowedOrigins []string
}

// NewHandler creates the API handler.
func NewHandler(engine *flags.Engine, log logger.LoggerInterface, opts Options) *Handler {
	h := &Handler{engine: engine, log: log, mux: http.NewServeMux(), corsOrigins: opts.CORSAllowedOrigins}
	h.registerAppConfig()
	h.registerAppConfigData()
	h.registerExtensions()
	h.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, &apiError{Status: http.StatusNotFound, Code: "UnknownOperationException",
			Message: fmt.Sprintf("No OpenFlags operation matches %s %s", r.Method, r.URL.Path)})
	})
	return h
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)
	w.Header().Set("X-Amzn-RequestId", id.NewUUID())
	h.mux.ServeHTTP(w, r)
}

// apiError is an error written on the wire.
type apiError struct {
	Status       int
	Code         string
	Message      string
	Reason       string
	ResourceName string
}

func (e *apiError) Error() string { return e.Code + ": " + e.Message }

// statusFor maps AppConfig error codes to HTTP statuses.
func statusFor(code string) int {
	switch code {
	case flags.CodeBadRequest:
		return http.StatusBadRequest
	case flags.CodeNotFound:
		return http.StatusNotFound
	case flags.CodeConflict:
		return http.StatusConflict
	case flags.CodeServiceQuotaExceeded:
		return http.StatusPaymentRequired
	case flags.CodePayloadTooLarge:
		return http.StatusRequestEntityTooLarge
	default:
		return http.StatusInternalServerError
	}
}

func toAPIError(err error) *apiError {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return &apiError{Status: http.StatusRequestEntityTooLarge, Code: flags.CodePayloadTooLarge, Message: "Request body is too large"}
	}
	fe := flags.AsError(err)
	return &apiError{Status: statusFor(fe.Code), Code: fe.Code, Message: fe.Message, Reason: fe.Reason, ResourceName: fe.ResourceName}
}

// writeError writes a restJson1 error: the code in the X-Amzn-ErrorType
// header and the body {"Message": ..., "Reason": ..., "ResourceName": ...}.
func writeError(w http.ResponseWriter, r *http.Request, err error) {
	ae := toAPIError(err)
	body := map[string]any{"Message": ae.Message, "message": ae.Message}
	if ae.Reason != "" {
		body["Reason"] = ae.Reason
	}
	if ae.ResourceName != "" {
		body["ResourceName"] = ae.ResourceName
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Amzn-ErrorType", ae.Code)
	w.WriteHeader(ae.Status)
	_ = json.NewEncoder(w).Encode(body)
}

// WriteError writes err in the restJson1 error format (used by the auth
// middleware).
func WriteError(w http.ResponseWriter, status int, code, message string) {
	writeError(w, nil, &apiError{Status: status, Code: code, Message: message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

// decodeJSON decodes an optional JSON body into out.
func decodeJSON(r *http.Request, out any) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return &apiError{Status: http.StatusBadRequest, Code: flags.CodeBadRequest, Message: "Invalid JSON body: " + err.Error()}
	}
	return nil
}

func badRequest(format string, args ...any) error {
	return &apiError{Status: http.StatusBadRequest, Code: flags.CodeBadRequest, Message: fmt.Sprintf(format, args...)}
}

// queryInt reads an optional integer query parameter.
func queryInt(r *http.Request, name string) (int, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, badRequest("%s must be an integer", name)
	}
	return n, nil
}

// pathInt reads an integer path value.
func pathInt(r *http.Request, name string) (int, error) {
	n, err := strconv.Atoi(r.PathValue(name))
	if err != nil {
		return 0, badRequest("%s must be an integer", name)
	}
	return n, nil
}

// actionFunc handles one operation and returns the status and body to write
// (nil body = no content).
type actionFunc func(ctx context.Context, r *http.Request) (int, any, error)

// handle registers an operation: it records metrics and writes the result.
func (h *Handler) handle(pattern, action string, fn actionFunc) {
	h.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		status, body, err := fn(r.Context(), r)
		if err != nil {
			ae := toAPIError(err)
			observeRequest(action, "error")
			if ae.Status >= 500 {
				h.log.Errorf("%s failed: %v", action, err)
			}
			writeError(w, r, ae)
			return
		}
		observeRequest(action, "success")
		if status == http.StatusNoContent || body == nil {
			w.WriteHeader(status)
			return
		}
		writeJSON(w, status, body)
	})
}

// raw registers an operation that writes its own response.
func (h *Handler) raw(pattern, action string, fn func(w http.ResponseWriter, r *http.Request) error) {
	h.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if err := fn(w, r); err != nil {
			ae := toAPIError(err)
			observeRequest(action, "error")
			if ae.Status >= 500 {
				h.log.Errorf("%s failed: %v", action, err)
			}
			writeError(w, r, ae)
			return
		}
		observeRequest(action, "success")
	})
}
