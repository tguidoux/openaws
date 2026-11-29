// Package handlers implements the OpenTickets API: AWS JSON 1.1 action
// dispatch ("X-Amz-Target: OpenTickets.<Action>") to the domain engine in
// pkgs/v1/tickets. Health, metrics, auth and the web UI come from the
// shared openaws server components (pkgs/v1/server).
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

const (
	// TargetHeader carries the action name (AWS JSON 1.1).
	TargetHeader = "X-Amz-Target"
	// JSONContentType is the AWS JSON 1.1 content type.
	JSONContentType = types.JSONContentType
	// TargetPrefix is the prefix of every X-Amz-Target value.
	TargetPrefix = types.TargetPrefix
)

// maxRequestBodySize bounds request bodies (largest input: a 100k-character
// issue description plus envelope).
const maxRequestBodySize = 1 << 20

// ErrorBody is the AWS JSON 1.1 error shape.
type ErrorBody struct {
	Type    string `json:"__type"`
	Message string `json:"message"`
}

// APIError is an error carrying an AWS error code and HTTP status.
type APIError struct {
	// Code is the AWS error code (e.g. "UnknownOperationException").
	Code string
	// Message is the human-readable error message.
	Message string
	// Status is the HTTP status code to write.
	Status int
}

// Error implements error.
func (e *APIError) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// Response is a successful action response.
type Response struct {
	// RequestID identifies the request in logs and the X-Amzn-RequestId header.
	RequestID string
	// Body is marshalled as the JSON response body.
	Body any
}

// actionFunc handles one decoded action.
type actionFunc func(ctx context.Context, body []byte) (any, error)

// Handler dispatches API actions to the engine.
type Handler struct {
	engine  *tickets.Engine
	log     logger.LoggerInterface
	actions map[string]actionFunc
}

// NewHandler creates an API handler for the given engine.
func NewHandler(engine *tickets.Engine, log logger.LoggerInterface) *Handler {
	h := &Handler{engine: engine, log: log, actions: make(map[string]actionFunc)}
	registerActions(h, engine)
	return h
}

// Actions returns the sorted list of supported action names.
func (h *Handler) Actions() []string {
	out := make([]string, 0, len(h.actions))
	for a := range h.actions {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// Handle dispatches an action. Unknown actions return the AWS
// UnknownOperationException error.
func (h *Handler) Handle(ctx context.Context, action string, body []byte) (*Response, *APIError) {
	fn, ok := h.actions[action]
	if !ok {
		observeRequest(action, "unknown")
		return nil, &APIError{
			Code:    types.ErrUnknownOperation,
			Message: fmt.Sprintf("The requested operation %q is not implemented by OpenTickets", action),
			Status:  http.StatusBadRequest,
		}
	}
	out, err := fn(ctx, body)
	if err != nil {
		e := types.AsError(err)
		observeRequest(action, "error")
		if e.HTTPStatusCode() >= 500 {
			h.log.Error("tickets action failed", map[string]any{"action": action, "error": err.Error()})
		}
		return nil, &APIError{Code: e.Code(), Message: e.Message(), Status: e.HTTPStatusCode()}
	}
	observeRequest(action, "success")
	if out == nil {
		out = struct{}{}
	}
	return &Response{RequestID: id.NewUUID(), Body: out}, nil
}

// ServeHTTP implements the AWS JSON 1.1 wire protocol: POST, action in
// X-Amz-Target, JSON body; errors as {"__type": "...", "message": "..."}.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteError(w, "", &APIError{Code: types.ErrUnknownOperation, Message: "OpenTickets API requests must use POST", Status: http.StatusMethodNotAllowed})
		return
	}
	action := ExtractAction(r.Header.Get(TargetHeader))
	if action == "" {
		WriteError(w, "", &APIError{Code: types.ErrUnknownOperation, Message: fmt.Sprintf("Missing or invalid %s header", TargetHeader), Status: http.StatusBadRequest})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBodySize))
	if err != nil {
		WriteError(w, "", &APIError{Code: types.ErrValidation, Message: "Request body too large or unreadable", Status: http.StatusRequestEntityTooLarge})
		return
	}
	resp, apiErr := h.Handle(r.Context(), action, body)
	if apiErr != nil {
		WriteError(w, id.NewUUID(), apiErr)
		return
	}
	data, err := json.Marshal(resp.Body)
	if err != nil {
		WriteError(w, resp.RequestID, &APIError{Code: types.ErrInternalServer, Message: "failed to marshal response", Status: http.StatusInternalServerError})
		return
	}
	w.Header().Set("Content-Type", JSONContentType)
	w.Header().Set("X-Amzn-RequestId", resp.RequestID)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// WriteError writes an AWS JSON 1.1 error response.
func WriteError(w http.ResponseWriter, requestID string, e *APIError) {
	if requestID == "" {
		requestID = id.NewUUID()
	}
	w.Header().Set("Content-Type", JSONContentType)
	w.Header().Set("X-Amzn-RequestId", requestID)
	w.Header().Set("X-Amzn-ErrorType", e.Code)
	w.WriteHeader(e.Status)
	_ = json.NewEncoder(w).Encode(ErrorBody{Type: e.Code, Message: e.Message})
}

// ExtractAction extracts the action name from an X-Amz-Target value
// (e.g. "OpenTickets.ListIssues" -> "ListIssues"). It returns "" when the
// header is missing or not prefixed with the service target prefix.
func ExtractAction(target string) string {
	if len(target) <= len(TargetPrefix) || !strings.HasPrefix(target, TargetPrefix) {
		return ""
	}
	return target[len(TargetPrefix):]
}

// decode unmarshals a request body; an empty body is treated as "{}".
func decode(body []byte, out any) error {
	if len(strings.TrimSpace(string(body))) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return types.NewError(types.ErrSerialization, http.StatusBadRequest, "Unable to parse request body: %v", err)
	}
	return nil
}

// register adds a typed action.
func register[In any, Out any](h *Handler, action string, fn func(ctx context.Context, in *In) (Out, error)) {
	h.actions[action] = func(ctx context.Context, body []byte) (any, error) {
		in := new(In)
		if err := decode(body, in); err != nil {
			return nil, err
		}
		return fn(ctx, in)
	}
}

// registerNoOutput adds a typed action whose response is "{}".
func registerNoOutput[In any](h *Handler, action string, fn func(ctx context.Context, in *In) error) {
	register(h, action, func(ctx context.Context, in *In) (struct{}, error) {
		return struct{}{}, fn(ctx, in)
	})
}
