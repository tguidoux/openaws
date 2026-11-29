// Package types holds the OpenTickets types shared by the domain engine and
// the server: the AWS-style error type and codes, ARNs, timestamps, tags,
// pagination helpers, the injectable clock and the caller context. It has no
// dependency on other OpenTickets packages.
package types

import (
	"errors"
	"fmt"
	"net/http"
)

// AWS-style error codes returned by the OpenTickets API.
const (
	ErrValidation           = "ValidationException"
	ErrResourceNotFound     = "ResourceNotFoundException"
	ErrConflict             = "ConflictException"
	ErrServiceQuotaExceeded = "ServiceQuotaExceededException"
	ErrAccessDenied         = "AccessDeniedException"
	ErrThrottling           = "ThrottlingException"
	ErrInternalServer       = "InternalServerException"
	ErrSerialization        = "SerializationException"
	ErrUnknownOperation     = "UnknownOperationException"
)

// Error is an AWS-compatible API error. Code is serialized as "__type" in
// AWS JSON 1.1 error responses.
type Error struct {
	code       string
	message    string
	httpStatus int
}

// Error implements error.
func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.code, e.message) }

// Code returns the AWS error code (e.g. "ResourceNotFoundException").
func (e *Error) Code() string { return e.code }

// Message returns the human-readable error message.
func (e *Error) Message() string { return e.message }

// HTTPStatusCode returns the HTTP status written for the error.
func (e *Error) HTTPStatusCode() int { return e.httpStatus }

// NewError builds an Error with an explicit HTTP status.
func NewError(code string, status int, format string, args ...any) *Error {
	return &Error{code: code, message: fmt.Sprintf(format, args...), httpStatus: status}
}

// NewValidationError reports an invalid request member.
func NewValidationError(format string, args ...any) *Error {
	return NewError(ErrValidation, http.StatusBadRequest, format, args...)
}

// NewNotFound reports a missing resource, e.g. NewNotFound("Issue", "ENG-1").
func NewNotFound(resourceType, id string) *Error {
	return NewError(ErrResourceNotFound, http.StatusNotFound, "%s %s does not exist", resourceType, id)
}

// NewConflict reports a request that conflicts with the current state.
func NewConflict(format string, args ...any) *Error {
	return NewError(ErrConflict, http.StatusConflict, format, args...)
}

// NewQuotaExceeded reports a request that exceeds a service quota.
func NewQuotaExceeded(format string, args ...any) *Error {
	return NewError(ErrServiceQuotaExceeded, http.StatusPaymentRequired, format, args...)
}

// NewInternalError reports an unexpected server-side failure.
func NewInternalError(format string, args ...any) *Error {
	return NewError(ErrInternalServer, http.StatusInternalServerError, format, args...)
}

// AsError extracts an *Error from err, wrapping unknown errors as
// InternalServerException so callers always get a well-formed AWS error.
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return NewInternalError("%s", err.Error())
}

// IsCode reports whether err is an *Error with the given code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.code == code
}
