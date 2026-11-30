package ecr

import (
	"errors"
	"fmt"
)

// Error codes returned by the engine. They are the AWS ECR error codes so
// the server can write them on the wire unchanged.
const (
	CodeRepositoryNotFound      = "RepositoryNotFoundException"
	CodeRepositoryNameExists    = "RepositoryAlreadyExistsException"
	CodeImageNotFound           = "ImageNotFoundException"
	CodeImageTagExists          = "ImageTagAlreadyExistsException"
	CodeImageDigestExists       = "ImageDigestAlreadyExistsException"
	CodeLayerNotFound           = "LayerNotFoundException"
	CodeLayerAlreadyExists      = "LayerAlreadyExistsException"
	CodeLayerPartTooSmall       = "LayerPartTooSmallException"
	CodeInvalidParameter        = "InvalidParameterException"
	CodeInvalidParameterComb    = "InvalidParameterCombinationException"
	CodeMissingParameter        = "MissingRequiredParameterException"
	CodePolicyNotFound          = "RepositoryPolicyNotFoundException"
	CodeLifecycleNotFound       = "LifecyclePolicyNotFoundException"
	CodeLifecyclePreviewNotFound = "LifecyclePolicyPreviewNotFoundException"
	CodeLifecyclePreviewRunning = "LifecyclePolicyPreviewInProgressException"
	CodeScanNotFound            = "ScanNotFoundException"
	CodeScanRunning             = "ScanInProgressException"
	CodeLimitExceeded           = "LimitExceededException"
	CodeUploadNotFound          = "UploadNotFoundException"
	CodeEmptyUpload             = "EmptyUploadException"
	CodeBlobNotFound            = "BlobNotFoundException" // OCI distribution errors
	CodeManifestNotFound        = "ManifestNotFoundException"
	CodeTagNotFound             = "TagNotFoundException"
	CodeDenied                  = "AccessDeniedException"
	CodeServer                  = "ServerException"
	CodePullThroughNotFound     = "PullThroughCacheRuleNotFoundException"
	CodePullThroughExists       = "PullThroughCacheRuleAlreadyExistsException"
	CodeUnsupported             = "UnsupportedCommandException"
	CodeRegistryPolicyNotFound  = "RegistryPolicyNotFoundException"
	CodeReplicationNotFound     = "ReplicationNotFoundException"
	CodeValidationException     = "ValidationException"
)

// Error is a domain error carrying an ECR error code.
type Error struct {
	// Code is the ECR error code (e.g. RepositoryNotFoundException).
	Code string
	// Message is the human-readable message.
	Message string
	// Status is the HTTP status the server writes (default 400).
	Status int
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// AsError extracts an *Error from err, wrapping unknown errors as
// ServerException.
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: CodeServer, Message: err.Error(), Status: 500}
}

// IsNotFound reports whether err is a not-found error.
func IsNotFound(err error) bool {
	var e *Error
	if !errors.As(err, &e) {
		return false
	}
	switch e.Code {
	case CodeRepositoryNotFound, CodeImageNotFound, CodePolicyNotFound, CodeLifecycleNotFound,
		CodeLifecyclePreviewNotFound, CodeScanNotFound, CodeUploadNotFound, CodePullThroughNotFound,
		CodeRegistryPolicyNotFound, CodeReplicationNotFound, CodeBlobNotFound, CodeManifestNotFound, CodeTagNotFound:
		return true
	}
	return false
}

func badRequest(format string, args ...any) *Error {
	return &Error{Code: CodeInvalidParameter, Message: fmt.Sprintf(format, args...)}
}

func validation(format string, args ...any) *Error {
	return &Error{Code: CodeValidationException, Message: fmt.Sprintf(format, args...)}
}

func notFound(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Status: 404}
}

func conflict(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func serverErr(format string, args ...any) *Error {
	return &Error{Code: CodeServer, Message: fmt.Sprintf(format, args...), Status: 500}
}
