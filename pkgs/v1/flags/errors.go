package flags

import (
	"errors"
	"fmt"
)

// Error codes returned by the engine. They are the AWS AppConfig error codes
// so the server can write them on the wire unchanged.
const (
	CodeBadRequest           = "BadRequestException"
	CodeNotFound             = "ResourceNotFoundException"
	CodeConflict             = "ConflictException"
	CodeServiceQuotaExceeded = "ServiceQuotaExceededException"
	CodePayloadTooLarge      = "PayloadTooLargeException"
	CodeInternal             = "InternalServerException"
)

// Error is a domain error carrying an AppConfig error code.
type Error struct {
	// Code is the AppConfig error code (e.g. ResourceNotFoundException).
	Code string
	// Message is the human-readable message.
	Message string
	// Reason qualifies a BadRequestException (e.g. InvalidConfiguration).
	Reason string
	// ResourceName names the missing resource of a ResourceNotFoundException.
	ResourceName string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// AsError extracts an *Error from err, wrapping unknown errors as
// InternalServerException.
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

func invalidConfiguration(err error) *Error {
	return &Error{Code: CodeBadRequest, Message: err.Error(), Reason: "InvalidConfiguration"}
}

func notFound(resource, format string, args ...any) *Error {
	return &Error{Code: CodeNotFound, Message: fmt.Sprintf(format, args...), ResourceName: resource}
}

func conflict(format string, args ...any) *Error {
	return &Error{Code: CodeConflict, Message: fmt.Sprintf(format, args...)}
}

// IsNotFound reports whether err is a ResourceNotFoundException.
func IsNotFound(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == CodeNotFound
}
