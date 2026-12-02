package sns

import (
	"errors"
	"fmt"
	"net/http"
)

// Error is a domain error carrying the AWS SNS error code and HTTP status.
type Error struct {
	// Code is the AWS error code (e.g. "NotFound", "InvalidParameter").
	Code string
	// Message is the human-readable error message.
	Message string
	// Status is the HTTP status code.
	Status int
}

// Error implements error.
func (e *Error) Error() string { return fmt.Sprintf("%s: %s", e.Code, e.Message) }

// AsError converts any error to an *Error (InternalError for unknown errors).
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: "InternalError", Message: err.Error(), Status: http.StatusInternalServerError}
}

func errInvalidParameter(format string, args ...any) error {
	return &Error{Code: "InvalidParameter", Message: "Invalid parameter: " + fmt.Sprintf(format, args...), Status: http.StatusBadRequest}
}

func errInvalidParameterValue(format string, args ...any) error {
	return &Error{Code: "InvalidParameterValue", Message: fmt.Sprintf(format, args...), Status: http.StatusBadRequest}
}

func errNotFound(format string, args ...any) error {
	return &Error{Code: "NotFound", Message: fmt.Sprintf(format, args...), Status: http.StatusNotFound}
}

func errResourceNotFound(format string, args ...any) error {
	return &Error{Code: "ResourceNotFound", Message: fmt.Sprintf(format, args...), Status: http.StatusNotFound}
}

func errAuthorization(format string, args ...any) error {
	return &Error{Code: "AuthorizationError", Message: fmt.Sprintf(format, args...), Status: http.StatusForbidden}
}

func errEndpointDisabled(arn string) error {
	return &Error{Code: "EndpointDisabled", Message: "Endpoint is disabled: " + arn, Status: http.StatusBadRequest}
}

func errPlatformApplicationDisabled(arn string) error {
	return &Error{Code: "PlatformApplicationDisabled", Message: "Platform application is disabled: " + arn, Status: http.StatusBadRequest}
}

func errTagLimit() error {
	return &Error{Code: "TagLimitExceeded", Message: "Could not complete request: tag quota of per resource exceeded", Status: http.StatusBadRequest}
}

func errTopicLimit() error {
	return &Error{Code: "TopicLimitExceeded", Message: "Topic limit exceeded", Status: http.StatusForbidden}
}

func errSubscriptionLimit() error {
	return &Error{Code: "SubscriptionLimitExceeded", Message: "Subscription limit exceeded", Status: http.StatusForbidden}
}

func errOptedOut(phone string) error {
	return &Error{Code: "InvalidParameter", Message: "Invalid parameter: PhoneNumber Reason: " + phone + " is opted out", Status: http.StatusBadRequest}
}

// Batch error codes.
var (
	errEmptyBatch           = &Error{Code: "EmptyBatchRequest", Message: "The batch request doesn't contain any entries.", Status: http.StatusBadRequest}
	errTooManyEntries       = &Error{Code: "TooManyEntriesInBatchRequest", Message: "The batch request contains more entries than permissible.", Status: http.StatusBadRequest}
	errBatchEntryIdsNotDist = &Error{Code: "BatchEntryIdsNotDistinct", Message: "Two or more batch entries in the request have the same Id.", Status: http.StatusBadRequest}
	errInvalidBatchEntryID  = &Error{Code: "InvalidBatchEntryId", Message: "The Id of a batch entry in a batch request doesn't abide by the specification.", Status: http.StatusBadRequest}
)
