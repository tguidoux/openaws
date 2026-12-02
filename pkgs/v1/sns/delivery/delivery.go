// Package delivery defines how OpenSNS hands messages to the outside world:
// one Provider per subscription protocol (HTTP/S, SQS, email, SMS) or mobile
// push platform (FCM, APNs, Web Push, fake). The engine (pkgs/v1/sns) builds
// the protocol payload and retries failed deliveries; providers only send.
package delivery

import (
	"context"
	"errors"
	"fmt"
)

// Message is one delivery attempt.
type Message struct {
	// Protocol is the subscription protocol ("http", "https", "sqs", "email",
	// "email-json", "sms", "application").
	Protocol string
	// Platform is the push platform for "application" ("GCM", "APNS", ...).
	Platform string
	// Target is the destination: URL, SQS queue ARN, email address, phone
	// number or device token.
	Target string
	// Body is the payload to send, already formatted for the protocol (SNS
	// JSON envelope, raw message, or platform payload).
	Body string
	// Subject is the email subject.
	Subject string
	// Headers are extra HTTP headers (x-amz-sns-* for HTTP/S).
	Headers map[string]string
	// Credential and Principal are the decrypted platform application
	// credentials (FCM service account JSON, APNs .p8 key + key ID...).
	Credential string
	Principal  string
	// AppAttributes are the platform application attributes (ApplePlatformTeamID,
	// ApplePlatformBundleID, ...).
	AppAttributes map[string]string
	// MessageAttributes are the SNS message attributes, used by providers
	// that map them (AWS.SNS.MOBILE.APNS.PUSH_TYPE, SQS message attributes...).
	MessageAttributes map[string]Attribute
	// MessageID is the SNS message ID.
	MessageID string
	// GroupID and DeduplicationID are set for FIFO topics.
	GroupID         string
	DeduplicationID string
	// Raw is true for raw message delivery (SQS providers then map the
	// message attributes to queue message attributes).
	Raw bool
}

// Attribute is a message attribute.
type Attribute struct {
	DataType    string
	StringValue string
	BinaryValue []byte
}

// Provider sends messages of one protocol or platform.
type Provider interface {
	// Deliver sends msg. Return an error wrapping ErrInvalidEndpoint when the
	// device token or address is permanently invalid (the engine disables
	// the endpoint), or Permanent(err) for errors that retrying won't fix.
	Deliver(ctx context.Context, msg *Message) error
}

// ProviderFunc adapts a function to Provider.
type ProviderFunc func(ctx context.Context, msg *Message) error

// Deliver implements Provider.
func (f ProviderFunc) Deliver(ctx context.Context, msg *Message) error { return f(ctx, msg) }

// ErrInvalidEndpoint marks a destination that will never accept messages
// (unregistered device token, invalid address).
var ErrInvalidEndpoint = errors.New("invalid endpoint")

type permanentError struct{ err error }

func (p permanentError) Error() string { return p.err.Error() }
func (p permanentError) Unwrap() error { return p.err }

// Permanent marks err as not retryable.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err: err}
}

// InvalidEndpoint returns a permanent error wrapping ErrInvalidEndpoint.
func InvalidEndpoint(format string, args ...any) error {
	return Permanent(fmt.Errorf("%w: %s", ErrInvalidEndpoint, fmt.Sprintf(format, args...)))
}

// IsPermanent reports whether err must not be retried.
func IsPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}

// IsInvalidEndpoint reports whether err means the endpoint is invalid.
func IsInvalidEndpoint(err error) bool { return errors.Is(err, ErrInvalidEndpoint) }

// HTTPStatusError classifies an HTTP response status: 4xx (except 408/429)
// are permanent, everything else is retryable.
func HTTPStatusError(status int, body string) error {
	err := fmt.Errorf("HTTP %d: %s", status, Truncate(body, 300))
	if status >= 400 && status < 500 && status != 408 && status != 429 {
		return Permanent(err)
	}
	return err
}

// Truncate shortens s to n bytes, adding an ellipsis.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
