// Package iamauth connects an openaws service to OpenIAM, so that one IAM
// system (users, groups, roles, policies, temporary credentials) authenticates
// and authorizes the requests of every registered service.
//
// When the shared `openaws.iam.url` setting is configured (env override
// OPENAWS__IAM__URL), the service's SigV4 middleware asks OpenIAM for the
// signing key of each access key (the secret never leaves OpenIAM) and gets the
// caller identity with its policies back. The service then evaluates every
// request locally with pkgs/v1/common/iampolicy: action "<service>:<Action>",
// the resource ARN, resource-based policies (SQS queue policies) and the
// request condition keys. Without the setting nothing changes: services keep
// their local credential store and allow every authenticated request.
//
// OpenIAM serves the internal API (InternalPathPrefix) on its API port,
// protected by the shared openaws token (`openaws.token`):
//
//	POST /openaws/iam/v1/signing-key   SigningKeyRequest -> AuthResponse
//	POST /openaws/iam/v1/authenticate  SecretRequest     -> AuthResponse
package iamauth

import (
	"context"
	"errors"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// InternalPathPrefix is the URL prefix of the OpenIAM internal API.
const InternalPathPrefix = "/openaws/iam/v1/"

// Config is the `iam` part of the shared `openaws` config section.
type Config struct {
	// URL is the OpenIAM API base URL (e.g. "http://iam:9380"). Empty
	// disables OpenIAM: the service uses its local credential store and does
	// not authorize requests.
	URL string `yaml:"url"`
	// CacheSeconds is how long resolved signing keys and identities are
	// cached (default 30, negative disables the cache). Policy changes and
	// key deletions take effect after at most this delay.
	CacheSeconds int `yaml:"cacheSeconds"`
}

// Enabled reports whether OpenIAM is configured.
func (c Config) Enabled() bool { return c.URL != "" }

func (c Config) cacheTTL() time.Duration {
	switch {
	case c.CacheSeconds < 0:
		return 0
	case c.CacheSeconds == 0:
		return 30 * time.Second
	default:
		return time.Duration(c.CacheSeconds) * time.Second
	}
}

// SigningKeyRequest asks OpenIAM for the SigV4 signing key of an access key.
type SigningKeyRequest struct {
	AccessKeyID  string `json:"accessKeyId"`
	SessionToken string `json:"sessionToken,omitempty"`
	Date         string `json:"date"`
	Region       string `json:"region"`
	Service      string `json:"service"`
}

// SecretRequest asks OpenIAM to check an access key's secret.
type SecretRequest struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken,omitempty"`
}

// AuthResponse is the answer of the internal API.
type AuthResponse struct {
	// SigningKey is the hex-encoded SigV4 signing key (signing-key requests).
	SigningKey string              `json:"signingKey,omitempty"`
	Identity   *iampolicy.Identity `json:"identity"`
}

// ErrorResponse is the error body of the internal API. Code is the AWS
// error code (InvalidClientTokenId, ExpiredToken, SignatureDoesNotMatch, ...).
type ErrorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Resolver is what OpenIAM implements to serve the internal API.
type Resolver interface {
	SigningKey(accessKeyID, sessionToken, date, region, service string) ([]byte, *iampolicy.Identity, error)
	AuthenticateSecret(accessKeyID, secret, sessionToken string) (*iampolicy.Identity, error)
}

// CodedError is an error carrying an AWS error code and HTTP status
// (pkgs/v1/iam.Error implements it).
type CodedError interface {
	error
	AWSCode() string
	AWSMessage() string
	HTTPStatus() int
}

// ServiceName maps a SigV4 signing name to the IAM service prefix of its
// actions (CloudWatch signs as "monitoring" but its actions are
// "cloudwatch:*").
func ServiceName(signingName string) string {
	if signingName == "monitoring" {
		return "cloudwatch"
	}
	return signingName
}

// Local adapts a Resolver running in the same process (OpenIAM itself) to
// middleware.KeyResolver.
type Local struct{ Resolver Resolver }

// SigningKey implements middleware.KeyResolver.
func (l Local) SigningKey(_ context.Context, accessKeyID, sessionToken, date, region, service string) ([]byte, *iampolicy.Identity, error) {
	key, id, err := l.Resolver.SigningKey(accessKeyID, sessionToken, date, region, service)
	return key, id, authError(err)
}

// AuthenticateSecret implements middleware.KeyResolver.
func (l Local) AuthenticateSecret(_ context.Context, accessKeyID, secret, sessionToken string) (*iampolicy.Identity, error) {
	id, err := l.Resolver.AuthenticateSecret(accessKeyID, secret, sessionToken)
	return id, authError(err)
}

// authError converts client errors of the resolver into *middleware.AuthError.
func authError(err error) error {
	var ce CodedError
	if errors.As(err, &ce) && ce.HTTPStatus() < 500 {
		return &middleware.AuthError{Code: ce.AWSCode(), Message: ce.AWSMessage()}
	}
	return err
}
