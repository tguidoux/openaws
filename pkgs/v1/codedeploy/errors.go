package codedeploy

import (
	"errors"
	"fmt"
)

// Error codes returned by the engine. They are the AWS CodeDeploy error
// codes so the server can write them on the wire unchanged.
const (
	CodeBadRequest         = "InvalidOperationException"
	CodeNotFound           = "ApplicationDoesNotExistException"
	CodeGroupNotFound      = "DeploymentGroupDoesNotExistException"
	CodeConfigNotFound     = "DeploymentConfigDoesNotExistException"
	CodeDeploymentNotFound = "DeploymentDoesNotExistException"
	CodeInstanceNotFound   = "InstanceIdNotRegisteredException"
	CodeRevisionNotFound   = "RevisionDoesNotExistException"
	CodeConflict           = "DeploymentLimitExceededException"
	CodeNameTaken          = "NameConflictException"
	CodeInvalidName        = "InvalidNameException"
	CodeInternal           = "InternalErrorException"
	// CodeNotReady is returned by ContinueDeployment for a deployment that
	// is not waiting in Ready.
	CodeNotReady = "DeploymentIsNotInReadyStateException"
	// CodeAlreadyCompleted is returned when reporting a lifecycle event of a
	// deployment that is no longer in progress.
	CodeAlreadyCompleted = "DeploymentAlreadyCompletedException"
	// CodeInvalidHookExecutionID is returned for a malformed
	// lifecycleEventHookExecutionId.
	CodeInvalidHookExecutionID = "InvalidLifecycleEventHookExecutionIdException"
)

// Error is a domain error carrying a CodeDeploy error code.
type Error struct {
	// Code is the CodeDeploy error code (e.g. ApplicationDoesNotExistException).
	Code string
	// Message is the human-readable message.
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// AsError extracts an *Error from err, wrapping unknown errors as
// InternalErrorException.
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: CodeInternal, Message: err.Error()}
}

func badRequest(format string, args ...any) *Error {
	return &Error{Code: CodeBadRequest, Message: fmt.Sprintf(format, args...)}
}

func notFound(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func conflict(format string, args ...any) *Error {
	return &Error{Code: CodeConflict, Message: fmt.Sprintf(format, args...)}
}

func nameTaken(format string, args ...any) *Error {
	return &Error{Code: CodeNameTaken, Message: fmt.Sprintf(format, args...)}
}

func invalidName(format string, args ...any) *Error {
	return &Error{Code: CodeInvalidName, Message: fmt.Sprintf(format, args...)}
}

// IsNotFound reports whether err is a not-found error.
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && (e.Code == CodeNotFound || e.Code == CodeGroupNotFound ||
		e.Code == CodeConfigNotFound || e.Code == CodeDeploymentNotFound ||
		e.Code == CodeInstanceNotFound || e.Code == CodeRevisionNotFound)
}
