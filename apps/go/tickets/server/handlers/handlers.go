// Package handlers implements the OpenTickets API: AWS JSON 1.1 action
// dispatch. Health, metrics, auth and the web UI come from the shared
// openaws server components (pkgs/v1/server).
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
)

const (
	// TargetHeader carries the action name (AWS JSON 1.1).
	TargetHeader = "X-Amz-Target"
	// JSONContentType is the AWS JSON 1.1 content type.
	JSONContentType = "application/x-amz-json-1.1"
	// TargetPrefix is the prefix of every X-Amz-Target value.
	TargetPrefix = "OpenTickets."
)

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

// Handler dispatches API actions.
type Handler struct {
	engine *tickets.Engine
	log    logger.LoggerInterface
}

// NewHandler creates an API handler for the given engine. The engine is the
// domain package (pkgs/v1/tickets); wire action implementations to it.
func NewHandler(engine *tickets.Engine, log logger.LoggerInterface) *Handler {
	return &Handler{engine: engine, log: log}
}

// actionFunc handles one API action.
type actionFunc func(ctx context.Context, body json.RawMessage) (any, *APIError)

// actions maps every implemented action name to its handler. The scaffold
// ships none; add one entry per AWS action you implement.
var actions = map[string]actionFunc{}

// Handle dispatches an action. Unknown actions return the AWS
// UnknownOperationException error, matching the real service.
func (h *Handler) Handle(ctx context.Context, action string, body []byte) (*Response, *APIError) {
	if fn, ok := actions[action]; ok {
		out, apiErr := fn(ctx, json.RawMessage(body))
		if apiErr != nil {
			observeRequest(action, "error")
			return nil, apiErr
		}
		observeRequest(action, "success")
		return &Response{RequestID: id.NewUUID(), Body: out}, nil
	}
	observeRequest(action, "unknown")
	return nil, &APIError{
		Code:    "UnknownOperationException",
		Message: fmt.Sprintf("The requested operation %q is not implemented by OpenTickets", action),
		Status:  http.StatusBadRequest,
	}
}

// ExtractAction extracts the action name from an X-Amz-Target value
// (e.g. "OpenTickets.ListThings" -> "ListThings"). It returns "" when
// the header is missing or not prefixed with the service target prefix.
func ExtractAction(target string) string {
	if len(target) <= len(TargetPrefix) || target[:len(TargetPrefix)] != TargetPrefix {
		return ""
	}
	return target[len(TargetPrefix):]
}
