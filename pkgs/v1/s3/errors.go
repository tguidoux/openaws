package s3

import (
	"errors"
	"fmt"
	"net/http"
)

// Error codes returned by the engine. They are the AWS S3 error codes, so the
// server writes them on the wire unchanged.
const (
	CodeAccessDenied              = "AccessDenied"
	CodeBadDigest                 = "BadDigest"
	CodeBucketAlreadyExists       = "BucketAlreadyExists"
	CodeBucketAlreadyOwnedByYou   = "BucketAlreadyOwnedByYou"
	CodeBucketNotEmpty            = "BucketNotEmpty"
	CodeEntityTooLarge            = "EntityTooLarge"
	CodeEntityTooSmall            = "EntityTooSmall"
	CodeInternalError             = "InternalError"
	CodeInvalidArgument           = "InvalidArgument"
	CodeInvalidBucketName         = "InvalidBucketName"
	CodeInvalidDigest             = "InvalidDigest"
	CodeInvalidPart               = "InvalidPart"
	CodeInvalidPartOrder          = "InvalidPartOrder"
	CodeInvalidRange              = "InvalidRange"
	CodeInvalidRequest            = "InvalidRequest"
	CodeInvalidTag                = "InvalidTag"
	CodeKeyTooLong                = "KeyTooLongError"
	CodeMalformedPolicy           = "MalformedPolicy"
	CodeMalformedXML              = "MalformedXML"
	CodeMethodNotAllowed          = "MethodNotAllowed"
	CodeNoSuchBucket              = "NoSuchBucket"
	CodeNoSuchBucketPolicy        = "NoSuchBucketPolicy"
	CodeNoSuchKey                 = "NoSuchKey"
	CodeNoSuchTagSet              = "NoSuchTagSet"
	CodeNoSuchUpload              = "NoSuchUpload"
	CodeNoSuchVersion             = "NoSuchVersion"
	CodeNotImplemented            = "NotImplemented"
	CodePreconditionFailed        = "PreconditionFailed"
	CodeNotModified               = "NotModified"
	CodeInvalidObjectState        = "InvalidObjectState"
	CodeNoSuchConfiguration       = "NoSuchConfiguration"
	CodeInvalidBucketState        = "InvalidBucketState"
	CodeIllegalVersioningConfig   = "IllegalVersioningConfigurationException"
	CodeXAmzContentSHA256Mismatch = "XAmzContentSHA256Mismatch"
)

// Error is a domain error carrying an S3 error code and HTTP status.
type Error struct {
	// Code is the S3 error code (e.g. NoSuchBucket).
	Code string
	// Message is the human-readable message.
	Message string
	// Status is the HTTP status the server writes.
	Status int
	// Resource is the bucket or key the error is about (optional).
	Resource string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// AsError extracts an *Error from err, wrapping unknown errors as
// InternalError.
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: CodeInternalError, Message: "We encountered an internal error. Please try again.", Status: http.StatusInternalServerError}
}

// IsCode reports whether err is an *Error with the given code.
func IsCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

func newErr(code string, status int, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Status: status}
}

func errNoSuchBucket(bucket string) *Error {
	e := newErr(CodeNoSuchBucket, http.StatusNotFound, "The specified bucket does not exist")
	e.Resource = bucket
	return e
}

func errNoSuchKey(key string) *Error {
	e := newErr(CodeNoSuchKey, http.StatusNotFound, "The specified key does not exist.")
	e.Resource = key
	return e
}

func errInvalidArgument(format string, args ...any) *Error {
	return newErr(CodeInvalidArgument, http.StatusBadRequest, format, args...)
}
