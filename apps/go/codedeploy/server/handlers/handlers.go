// Package handlers implements the OpenCodeDeploy API: AWS JSON 1.1 action
// dispatch. Health, metrics, auth and the web UI come from the shared
// openaws server components (pkgs/v1/server).
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/common/id"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

const (
	// TargetHeader carries the action name (AWS JSON 1.1).
	TargetHeader = "X-Amz-Target"
	// JSONContentType is the AWS JSON 1.1 content type.
	JSONContentType = "application/x-amz-json-1.1"
	// TargetPrefix is the OpenCodeDeploy X-Amz-Target prefix.
	TargetPrefix = "OpenCodeDeploy."
	// AWSTargetPrefix is the X-Amz-Target prefix the AWS SDKs and CLI send.
	AWSTargetPrefix = "CodeDeploy_20141006."
)

// targetPrefixes are the accepted X-Amz-Target prefixes.
var targetPrefixes = []string{TargetPrefix, AWSTargetPrefix}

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
	engine *codedeploy.Engine
	log    logger.LoggerInterface
}

// NewHandler creates an API handler for the given engine.
func NewHandler(engine *codedeploy.Engine, log logger.LoggerInterface) *Handler {
	h := &Handler{engine: engine, log: log}
	return h
}

// actionFunc handles one API action. The receiver comes first because the
// map stores method expressions.
type actionFunc func(h *Handler, ctx context.Context, body json.RawMessage) (any, *APIError)

// actions maps every implemented action name to its handler.
var actions = map[string]actionFunc{
	// Applications
	"CreateApplication": (*Handler).createApplication,
	"GetApplication":    (*Handler).getApplication,
	"UpdateApplication": (*Handler).updateApplication,
	"DeleteApplication": (*Handler).deleteApplication,
	"ListApplications":  (*Handler).listApplications,

	// Deployment groups
	"CreateDeploymentGroup": (*Handler).createDeploymentGroup,
	"GetDeploymentGroup":    (*Handler).getDeploymentGroup,
	"UpdateDeploymentGroup": (*Handler).updateDeploymentGroup,
	"DeleteDeploymentGroup": (*Handler).deleteDeploymentGroup,
	"ListDeploymentGroups":  (*Handler).listDeploymentGroups,

	// Deployment configurations
	"CreateDeploymentConfig": (*Handler).createDeploymentConfig,
	"GetDeploymentConfig":    (*Handler).getDeploymentConfig,
	"DeleteDeploymentConfig": (*Handler).deleteDeploymentConfig,
	"ListDeploymentConfigs":  (*Handler).listDeploymentConfigs,

	// Deployments
	"CreateDeployment":                     (*Handler).createDeployment,
	"GetDeployment":                        (*Handler).getDeployment,
	"StopDeployment":                       (*Handler).stopDeployment,
	"ListDeployments":                      (*Handler).listDeployments,
	"BatchGetDeployments":                  (*Handler).batchGetDeployments,
	"GetDeploymentTarget":                  (*Handler).getDeploymentTarget,
	"ListDeploymentTargets":                (*Handler).listDeploymentTargets,
	"ContinueDeployment":                   (*Handler).continueDeployment,
	"PutLifecycleEventHookExecutionStatus": (*Handler).putLifecycleEventHookExecutionStatus,

	// Revisions
	"RegisterApplicationRevision": (*Handler).registerApplicationRevision,
	"GetApplicationRevision":      (*Handler).getApplicationRevision,
	"ListApplicationRevisions":    (*Handler).listApplicationRevisions,

	// Instances
	"ListDeploymentInstances": (*Handler).listDeploymentInstances,

	// Tags
	"TagResource":         (*Handler).tagResource,
	"UntagResource":       (*Handler).untagResource,
	"ListTagsForResource": (*Handler).listTagsForResource,
}

// Handle dispatches an action. Unknown actions return the AWS
// UnknownOperationException error, matching the real service.
func (h *Handler) Handle(ctx context.Context, action string, body []byte) (*Response, *APIError) {
	if method, ok := actions[action]; ok {
		out, apiErr := method(h, ctx, json.RawMessage(body))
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
		Message: fmt.Sprintf("The requested operation %q is not implemented by OpenCodeDeploy", action),
		Status:  http.StatusBadRequest,
	}
}

// ExtractAction extracts the action name from an X-Amz-Target value
// ("OpenCodeDeploy.ListThings" or "CodeDeploy_20141006.ListThings" ->
// "ListThings"). It returns "" when the header is missing or has no accepted
// prefix.
func ExtractAction(target string) string {
	prefix := MatchedPrefix(target)
	if prefix == "" || len(target) == len(prefix) {
		return ""
	}
	return target[len(prefix):]
}

// MatchedPrefix returns the accepted X-Amz-Target prefix of target, or "".
func MatchedPrefix(target string) string {
	for _, p := range targetPrefixes {
		if strings.HasPrefix(target, p) {
			return p
		}
	}
	return ""
}
