package middleware

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
)

// KeyResolver authenticates access keys with OpenIAM instead of a local
// credential store (see pkgs/v1/server/iamauth). Errors of type *AuthError are
// written as is; other errors fail closed with ServiceUnavailable.
type KeyResolver interface {
	// SigningKey returns the SigV4 signing key of an access key for one
	// credential scope, and the identity it belongs to.
	SigningKey(ctx context.Context, accessKeyID, sessionToken, date, region, service string) ([]byte, *iampolicy.Identity, error)
	// AuthenticateSecret checks an access key's secret (legacy query auth).
	AuthenticateSecret(ctx context.Context, accessKeyID, secret, sessionToken string) (*iampolicy.Identity, error)
}

// AuthError is an authentication or authorization failure with its AWS
// error code.
type AuthError struct {
	Code    string
	Message string
}

func (e *AuthError) Error() string { return e.Code + ": " + e.Message }

// AuthOptions configures the shared SigV4 authentication middleware. Each
// openaws service injects its wire format and policy so the AWS-visible
// behaviour stays exactly as before the middleware was shared.
type AuthOptions struct {
	// CredStore validates access keys. When nil, auth is disabled and the
	// middleware lets every request through.
	CredStore credentials.CredentialStore

	// Service is the AWS service name that must appear in the SigV4
	// credential scope (e.g. "ssm", "sqs").
	Service string

	// ExpectedRegion validates the region in the SigV4 credential scope.
	// Empty disables the region check.
	ExpectedRegion string

	// ExemptPrefixes are request path prefixes that skip SigV4 verification
	// because they are authenticated by other means (e.g. agent bearer
	// tokens). SSM uses /agent/ and /v1/data-channel/.
	ExemptPrefixes []string

	// AnonymousActions are Query protocol actions served without
	// credentials (STS AssumeRoleWithWebIdentity, AssumeRoleWithSAML). The
	// action is read from the form body or the URL. Requests that carry an
	// Authorization header, a security token or presigned/legacy
	// credentials are still verified; the handler must authorize the call
	// by other means (the role trust policy).
	AnonymousActions []string

	// Anonymous, when non-nil, serves unsigned requests (no Authorization
	// header, no presigned or legacy query credentials and no security
	// token) as the anonymous principal instead of rejecting them with
	// MissingAuthenticationToken. It authorizes the request and returns the
	// request to serve (its context may be decorated) or an error, written
	// like Authorize denials (*AuthError codes as is, other errors as
	// AccessDeniedCode). S3 authorizes them with bucket policies that grant
	// Principal "*". Ignored with AllowLegacyQueryAuth (form-body
	// credentials are not inspected).
	Anonymous func(r *http.Request) (*http.Request, error)

	// WriteError renders an authentication failure in the service's wire
	// format: SSM writes AWS JSON 1.1 errors (HTTP 400), SQS writes Query
	// Protocol XML errors (HTTP 403). It must not return.
	WriteError func(w http.ResponseWriter, code, message string)

	// AllowLegacyQueryAuth enables the AWS Query Protocol fallback:
	// AWSAccessKeyId / AWSSecretAccessKey form or query parameters (used by
	// awslocal and older SDKs). SQS enables this; SSM requires SigV4.
	AllowLegacyQueryAuth bool

	// StrictSigV4Checks enables the stricter request checks that bound
	// replay of captured requests: the X-Amz-Date must be within
	// maxClockSkew of the server clock, the credential scope date must
	// match X-Amz-Date, and the security-relevant headers (host, the
	// timestamp, X-Amz-Target when present) must be signed.
	StrictSigV4Checks bool

	// EscapedPathSigning builds the canonical URI from the request's
	// escaped path, URI-encoded once more, which is how AWS SDKs sign
	// restJson1 / restXml services other than S3 (AppConfig, Lambda, ...).
	// Required when path segments contain reserved characters such as the
	// ':' and '/' of an ARN. JSON and Query protocol services always POST
	// to "/" and can leave it off.
	EscapedPathSigning bool

	// AdditionalServices are other SigV4 service names accepted in the
	// credential scope (OpenIAM serves both "iam" and "sts").
	AdditionalServices []string

	// IAM, when non-nil, authenticates access keys with OpenIAM (users,
	// roles and temporary credentials) instead of CredStore, and stores the
	// identity in the request context (iampolicy.IdentityFromContext).
	IAM KeyResolver

	// Authorize, when non-nil, authorizes every authenticated request. It
	// receives the request (body already read) and the IAM identity (nil
	// when authenticated by CredStore). A non-nil error denies the request:
	// *AuthError codes are written as is, other errors as AccessDeniedCode.
	Authorize func(r *http.Request, body []byte, id *iampolicy.Identity) error

	// AccessDeniedCode is the error code of denied requests (default
	// "AccessDenied"; JSON services use "AccessDeniedException").
	AccessDeniedCode string

	// WithCredential, when non-nil, decorates the request context with the
	// authenticated credential (e.g. SSM stores the caller identity for
	// LastModifiedUser and session ownership).
	WithCredential func(ctx context.Context, cred *credentials.Credential) context.Context

	// StreamingBody leaves the request body unread (S3 objects can be
	// gigabytes): the payload hash comes from the X-Amz-Content-Sha256
	// header, which is required. A hex SHA-256 is verified while the handler
	// reads the body (the read fails with ErrContentSHA256Mismatch at EOF);
	// UNSIGNED-PAYLOAD and the STREAMING-* aws-chunked modes are accepted and
	// the signing details are stored in the request context (SigV4FromContext)
	// so the handler can verify chunk signatures (NewChunkedReader).
	// Authorize then receives a nil body.
	StreamingBody bool

	// AllowPresignedURLs accepts SigV4 query-string authentication
	// (X-Amz-Algorithm, X-Amz-Credential, X-Amz-Signature, ... in the URL),
	// as produced by the SDK presigners. The URL expires after X-Amz-Expires
	// seconds (at most 7 days).
	AllowPresignedURLs bool

	// MaxBodyBytes bounds how much of the request body is read to verify the
	// SigV4 payload hash (default 1 MiB). A larger body fails verification.
	MaxBodyBytes int64

	// Log receives authentication warnings.
	Log logger.LoggerInterface
}

// Payload hash values of the X-Amz-Content-Sha256 header (StreamingBody).
const (
	UnsignedPayload                 = "UNSIGNED-PAYLOAD"
	StreamingSignedPayload          = "STREAMING-AWS4-HMAC-SHA256-PAYLOAD"
	StreamingSignedPayloadTrailer   = "STREAMING-AWS4-HMAC-SHA256-PAYLOAD-TRAILER"
	StreamingUnsignedPayloadTrailer = "STREAMING-UNSIGNED-PAYLOAD-TRAILER"
)

// ErrContentSHA256Mismatch is returned by the request body (StreamingBody)
// when its SHA-256 does not match the signed X-Amz-Content-Sha256 header.
var ErrContentSHA256Mismatch = errors.New("the provided 'x-amz-content-sha256' header does not match what was computed")

// SigV4Info describes a verified SigV4 request, for handlers that verify
// aws-chunked chunk signatures (StreamingBody).
type SigV4Info struct {
	// SigningKey is the derived signing key of the request's credential scope.
	SigningKey []byte
	// AmzDate is the request timestamp (YYYYMMDDTHHMMSSZ).
	AmzDate string
	// Scope is the credential scope (date/region/service/aws4_request).
	Scope string
	// Signature is the request (seed) signature.
	Signature string
	// PayloadHash is the X-Amz-Content-Sha256 value that was signed.
	PayloadHash string
	// Presigned is true for query-string (presigned URL) authentication.
	Presigned bool
}

type sigV4ContextKey struct{}

// SigV4FromContext returns the SigV4 details stored by the middleware, or
// nil when the request was not SigV4-authenticated.
func SigV4FromContext(ctx context.Context) *SigV4Info {
	info, _ := ctx.Value(sigV4ContextKey{}).(*SigV4Info)
	return info
}

// WithSigV4 stores SigV4 details in ctx (used by the middleware and tests).
func WithSigV4(ctx context.Context, info *SigV4Info) context.Context {
	return context.WithValue(ctx, sigV4ContextKey{}, info)
}

const (
	// sigV4Algorithm is the AWS Signature Version 4 algorithm identifier.
	sigV4Algorithm = "AWS4-HMAC-SHA256"
	// maxBodySize limits how much of the request body the middleware reads for
	// signature verification. Matches the request handlers' limit.
	maxBodySize = 1 << 20 // 1 MiB
	// maxClockSkew is how far X-Amz-Date may drift from the server clock,
	// matching AWS. It bounds the replay window of a captured request.
	maxClockSkew  = 15 * time.Minute
	amzDateFormat = "20060102T150405Z"
)

// IsExemptPath reports whether path matches any of the given exempt prefixes.
func IsExemptPath(path string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(path, p) {
			return true
		}
	}
	return false
}

// Auth creates a middleware that validates credentials against the store
// using AWS Signature Version 4 (and, when enabled, the legacy query
// protocol). If the store is nil, the middleware is a no-op (auth disabled).
//
// The middleware parses the Authorization header, reconstructs the canonical
// request, derives the signing key using the stored secret, and verifies the
// signature. This allows standard aws-cli and AWS SDK clients to work
// without modification.
func Auth(opts AuthOptions) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if (opts.CredStore == nil && opts.IAM == nil) || IsExemptPath(r.URL.Path, opts.ExemptPrefixes) {
				next.ServeHTTP(w, r)
				return
			}

			if opts.isAnonymousAction(r) {
				next.ServeHTTP(w, r)
				return
			}

			if opts.Anonymous != nil && !opts.AllowLegacyQueryAuth && IsUnsigned(r) {
				opts.serveAnonymous(w, r, next)
				return
			}

			authHeader := r.Header.Get("Authorization")
			if opts.AllowPresignedURLs && authHeader == "" && r.URL.Query().Get("X-Amz-Algorithm") != "" {
				opts.verifyPresigned(w, r, next)
				return
			}
			if strings.HasPrefix(authHeader, sigV4Algorithm) {
				opts.verifySigV4(w, r, next)
				return
			}

			if opts.AllowLegacyQueryAuth {
				opts.verifyLegacyQuery(w, r, next)
				return
			}

			opts.WriteError(w, "MissingAuthenticationTokenException",
				"Request is missing Authentication Token")
			opts.Log.Warningf("missing SigV4 Authorization header for request %s %s", r.Method, r.URL.Path)
		})
	}
}

// IsUnsigned reports whether r carries no credentials at all: no
// Authorization header, no security token and no presigned (SigV4 or SigV2)
// or legacy query credentials.
func IsUnsigned(r *http.Request) bool {
	if r.Header.Get("Authorization") != "" || r.Header.Get("X-Amz-Security-Token") != "" {
		return false
	}
	query := r.URL.Query()
	for _, k := range []string{"X-Amz-Algorithm", "X-Amz-Credential", "X-Amz-Signature", "X-Amz-Security-Token", "AWSAccessKeyId", "Signature"} {
		if query.Has(k) {
			return false
		}
	}
	return true
}

// serveAnonymous authorizes an unsigned request with opts.Anonymous.
func (o AuthOptions) serveAnonymous(w http.ResponseWriter, r *http.Request, next http.Handler) {
	served, err := o.Anonymous(r)
	if err != nil {
		o.writeAccessDenied(w, r, err)
		return
	}
	next.ServeHTTP(w, served)
}

// isAnonymousAction reports whether r is an unsigned call of one of the
// AnonymousActions. The bounded body is read and restored for the handler.
func (o AuthOptions) isAnonymousAction(r *http.Request) bool {
	if len(o.AnonymousActions) == 0 || r.Header.Get("Authorization") != "" || r.Header.Get("X-Amz-Security-Token") != "" {
		return false
	}
	query := r.URL.Query()
	if query.Get("X-Amz-Algorithm") != "" || query.Get("X-Amz-Security-Token") != "" || query.Get("AWSAccessKeyId") != "" {
		return false
	}
	params := query
	if r.Method == http.MethodPost && r.Body != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBodySize))
		if err != nil {
			return false
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		form, err := url.ParseQuery(string(body))
		if err != nil {
			return false
		}
		if form.Get("AWSAccessKeyId") != "" || form.Get("X-Amz-Security-Token") != "" {
			return false
		}
		if form.Has("Action") {
			params = form
		}
	}
	action := params.Get("Action")
	return action != "" && slices.Contains(o.AnonymousActions, action)
}

// ---------------------------------------------------------------------------
// Legacy Query Protocol authentication
// ---------------------------------------------------------------------------

// verifyLegacyQuery validates requests using AWSAccessKeyId / AWSSecretAccessKey
// form parameters. This is the simplest auth method, used by awslocal and
// clients configured with legacy query auth.
func (o AuthOptions) verifyLegacyQuery(w http.ResponseWriter, r *http.Request, next http.Handler) {
	accessKeyID, secretAccessKey := extractLegacyCredentials(r)
	if accessKeyID == "" || secretAccessKey == "" {
		o.WriteError(w, "MissingAuthenticationToken",
			"Request must contain a valid AWS Access Key ID and Secret Access Key.")
		o.Log.Warningf("missing credentials for request %s %s", r.Method, r.URL.Path)
		return
	}

	if o.IAM != nil {
		id, err := o.IAM.AuthenticateSecret(r.Context(), accessKeyID, secretAccessKey, sessionToken(r))
		if err != nil {
			o.writeResolverError(w, r, accessKeyID, err)
			return
		}
		o.serveAuthenticated(w, r, next, nil, id)
		return
	}

	cred, err := o.CredStore.GetByAccessKeyID(accessKeyID)
	if err != nil {
		o.WriteError(w, "InvalidClientTokenId",
			"The AWS Access Key Id you provided does not exist in our records.")
		o.Log.Warningf("invalid access key ID %q for request %s %s", accessKeyID, r.Method, r.URL.Path)
		return
	}

	if subtle.ConstantTimeCompare([]byte(cred.SecretAccessKey), []byte(secretAccessKey)) != 1 {
		o.WriteError(w, "SignatureDoesNotMatch",
			"The request signature we calculated does not match the signature you provided.")
		o.Log.Warningf("secret mismatch for access key ID %q for request %s %s", accessKeyID, r.Method, r.URL.Path)
		return
	}

	o.serveAuthenticated(w, r, next, cred, nil)
}

// sessionToken returns the STS session token of a request (header or
// presigned query parameter).
func sessionToken(r *http.Request) string {
	if t := r.Header.Get("X-Amz-Security-Token"); t != "" {
		return t
	}
	return r.URL.Query().Get("X-Amz-Security-Token")
}

// writeResolverError writes an OpenIAM authentication failure.
func (o AuthOptions) writeResolverError(w http.ResponseWriter, r *http.Request, accessKeyID string, err error) {
	var ae *AuthError
	if errors.As(err, &ae) {
		o.WriteError(w, ae.Code, ae.Message)
		o.Log.Warningf("OpenIAM rejected access key ID %q for request %s %s: %s", accessKeyID, r.Method, r.URL.Path, ae.Code)
		return
	}
	o.WriteError(w, "ServiceUnavailable", "The request could not be authenticated: OpenIAM is unavailable.")
	o.Log.Errorf("OpenIAM authentication failed for request %s %s: %v", r.Method, r.URL.Path, err)
}

// serveAuthenticated decorates the context of an authenticated request,
// authorizes it and calls next.
func (o AuthOptions) serveAuthenticated(w http.ResponseWriter, r *http.Request, next http.Handler, cred *credentials.Credential, id *iampolicy.Identity) {
	ctx := r.Context()
	if id != nil {
		ctx = iampolicy.WithIdentity(ctx, id)
		if cred == nil {
			cred = &credentials.Credential{AccessKeyID: id.AccessKeyID, Label: id.DisplayName(), AccountID: id.Account}
		}
	}
	if o.WithCredential != nil && cred != nil {
		ctx = o.WithCredential(ctx, cred)
	}
	r = r.WithContext(ctx)

	if o.Authorize != nil && o.StreamingBody {
		if err := o.Authorize(r, nil, id); err != nil {
			o.writeAccessDenied(w, r, err)
			return
		}
	} else if o.Authorize != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBodySize))
		if err != nil {
			o.WriteError(w, "InternalError", "Failed to read request body.")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if err := o.Authorize(r, body, id); err != nil {
			o.writeAccessDenied(w, r, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	next.ServeHTTP(w, r)
}

// writeAccessDenied writes an authorization failure.
func (o AuthOptions) writeAccessDenied(w http.ResponseWriter, r *http.Request, err error) {
	code := o.AccessDeniedCode
	if code == "" {
		code = "AccessDenied"
	}
	msg := err.Error()
	var ae *AuthError
	if errors.As(err, &ae) {
		code, msg = ae.Code, ae.Message
	}
	o.WriteError(w, code, msg)
	o.Log.Warningf("access denied for request %s %s: %s", r.Method, r.URL.Path, msg)
}

// extractLegacyCredentials pulls AWSAccessKeyId and AWSSecretAccessKey from
// the URL query string or POST form body.
func extractLegacyCredentials(r *http.Request) (accessKeyID, secretAccessKey string) {
	accessKeyID = r.URL.Query().Get("AWSAccessKeyId")
	secretAccessKey = r.URL.Query().Get("AWSSecretAccessKey")

	if accessKeyID != "" && secretAccessKey != "" {
		return accessKeyID, secretAccessKey
	}

	// For POST with form body, parse the body to extract credentials.
	// We restore the body so downstream handlers can read it again.
	if r.Method == http.MethodPost && (accessKeyID == "" || secretAccessKey == "") {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBodySize))
		if err == nil {
			// Restore body for downstream handlers
			r.Body = io.NopCloser(bytes.NewReader(body))
			values, parseErr := url.ParseQuery(string(body))
			if parseErr == nil {
				if accessKeyID == "" {
					accessKeyID = values.Get("AWSAccessKeyId")
				}
				if secretAccessKey == "" {
					secretAccessKey = values.Get("AWSSecretAccessKey")
				}
			}
		}
	}

	return accessKeyID, secretAccessKey
}

// ---------------------------------------------------------------------------
// AWS Signature Version 4 verification
// ---------------------------------------------------------------------------

// missingSignedHeaders returns the first security-relevant header that is
// not covered by the signature: host, the timestamp, and X-Amz-Target (which
// selects the operation) when present.
func missingSignedHeaders(r *http.Request, signedHeaders string) string {
	signed := map[string]bool{}
	for _, h := range strings.Split(signedHeaders, ";") {
		signed[strings.ToLower(strings.TrimSpace(h))] = true
	}
	if !signed["host"] {
		return "host"
	}
	if r.Header.Get("X-Amz-Date") != "" {
		if !signed["x-amz-date"] {
			return "x-amz-date"
		}
	} else if !signed["date"] {
		return "date"
	}
	if r.Header.Get("X-Amz-Target") != "" && !signed["x-amz-target"] {
		return "x-amz-target"
	}
	return ""
}

// sigV4Components holds the parsed parts of the Authorization header.
type sigV4Components struct {
	AccessKeyID   string
	Date          string // YYYYMMDD
	Region        string
	Service       string
	SignedHeaders string
	Signature     string
	credentialStr string // full credential scope: date/region/service/aws4_request
}

// VerifyRequest verifies the AWS Signature Version 4 of a request served
// outside the Auth middleware (metric intakes, registries, ...): an
// Authorization header, or SigV4 query parameters when AllowPresignedURLs is
// set, including the X-Amz-Security-Token of temporary credentials. It uses
// the same checks as Auth (credential scope service and region, strict
// replay checks, payload hash) and resolves the access key with opts.IAM
// (OpenIAM) or opts.CredStore. WriteError and Authorize are not used.
//
// It returns the request to serve (body restored, or wrapped with
// StreamingBody), and the local credential (CredStore) or the OpenIAM
// identity. Client failures are *AuthError; other errors mean OpenIAM is
// unavailable.
func VerifyRequest(r *http.Request, opts AuthOptions) (*http.Request, *credentials.Credential, *iampolicy.Identity, error) {
	if opts.CredStore == nil && opts.IAM == nil {
		return nil, nil, nil, &AuthError{Code: "InvalidClientTokenId", Message: "SigV4 authentication is not configured."}
	}
	authHeader := r.Header.Get("Authorization")
	if opts.AllowPresignedURLs && authHeader == "" && r.URL.Query().Get("X-Amz-Algorithm") != "" {
		return opts.checkPresigned(r)
	}
	if strings.HasPrefix(authHeader, sigV4Algorithm) {
		return opts.checkSigV4(r)
	}
	return nil, nil, nil, &AuthError{Code: "MissingAuthenticationToken", Message: "Request is missing a SigV4 signature."}
}

// IsSigV4 reports whether r carries a SigV4 signature: an
// "AWS4-HMAC-SHA256" Authorization header or SigV4 query parameters.
func IsSigV4(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("Authorization"), sigV4Algorithm) || r.URL.Query().Get("X-Amz-Algorithm") != ""
}

// warnf logs an authentication warning (Log may be nil for VerifyRequest).
func (o AuthOptions) warnf(format string, args ...any) {
	if o.Log != nil {
		o.Log.Warningf(format, args...)
	}
}

// writeVerifyError writes a failure of checkSigV4 / checkPresigned.
func (o AuthOptions) writeVerifyError(w http.ResponseWriter, r *http.Request, err error) {
	var ae *AuthError
	if errors.As(err, &ae) {
		o.WriteError(w, ae.Code, ae.Message)
		return
	}
	o.WriteError(w, "ServiceUnavailable", "The request could not be authenticated: OpenIAM is unavailable.")
	if o.Log != nil {
		o.Log.Errorf("OpenIAM authentication failed for request %s %s: %v", r.Method, r.URL.Path, err)
	}
}

// verifySigV4 verifies an AWS Signature Version 4 request (checkSigV4) and
// serves it.
func (o AuthOptions) verifySigV4(w http.ResponseWriter, r *http.Request, next http.Handler) {
	r, cred, identity, err := o.checkSigV4(r)
	if err != nil {
		o.writeVerifyError(w, r, err)
		return
	}
	o.serveAuthenticated(w, r, next, cred, identity)
}

// authErr returns an *AuthError (an authentication failure).
func authErr(code, message string) error { return &AuthError{Code: code, Message: message} }

// checkSigV4 verifies an AWS Signature Version 4 request.
// The algorithm:
//  1. Parse the Authorization header to extract credential scope, signed headers, and signature.
//  2. Read the request body (for the payload hash) and restore it for downstream handlers.
//  3. Build the canonical request from method, URI, query string, headers, and payload hash.
//  4. Build the string-to-sign: algorithm + timestamp + scope + SHA256(canonical request).
//  5. Derive the signing key: HMAC chain using "AWS4" + secret, date, region, service, "aws4_request".
//  6. Compute the signature and compare with the provided one.
func (o AuthOptions) checkSigV4(r *http.Request) (*http.Request, *credentials.Credential, *iampolicy.Identity, error) {
	// Parse the Authorization header
	parts, err := parseSigV4AuthHeader(r.Header.Get("Authorization"))
	if err != nil {
		o.warnf("failed to parse SigV4 header for request %s %s: %v", r.Method, r.URL.Path, err)
		return r, nil, nil, authErr("IncompleteSignature", err.Error())
	}

	if err := o.checkScope(r, parts); err != nil {
		return r, nil, nil, err
	}

	signingKey, cred, identity, err := o.resolveSigningKey(r, parts)
	if err != nil {
		return r, nil, nil, err
	}

	payloadHash, err := o.payloadHash(r, parts.AccessKeyID)
	if err != nil {
		return r, nil, nil, err
	}

	amzDate := r.Header.Get("X-Amz-Date")
	if amzDate == "" {
		amzDate = r.Header.Get("Date")
	}

	// Strict request checks (SSM): bound replay of captured requests.
	if o.StrictSigV4Checks {
		signedAt, err := time.Parse(amzDateFormat, amzDate)
		if err != nil {
			o.warnf("invalid X-Amz-Date %q for request %s %s", amzDate, r.Method, r.URL.Path)
			return r, nil, nil, authErr("IncompleteSignature", "X-Amz-Date must be in ISO8601 basic format (YYYYMMDDTHHMMSSZ).")
		}
		if skew := time.Since(signedAt); skew > maxClockSkew || skew < -maxClockSkew {
			o.warnf("SigV4 clock skew %s for access key ID %q", skew, parts.AccessKeyID)
			return r, nil, nil, authErr("InvalidSignatureException",
				"Signature expired: request time is too far from the server time (max skew 15 minutes).")
		}
		if amzDate[:8] != parts.Date {
			o.warnf("SigV4 scope date %q does not match %q", parts.Date, amzDate)
			return r, nil, nil, authErr("InvalidSignatureException", "Credential scope date does not match X-Amz-Date.")
		}
		if missing := missingSignedHeaders(r, parts.SignedHeaders); missing != "" {
			o.warnf("SigV4 request does not sign %q", missing)
			return r, nil, nil, authErr("InvalidSignatureException",
				fmt.Sprintf("Header %q must be included in SignedHeaders.", missing))
		}
	}

	// Build the canonical request
	canonicalReq := buildCanonicalRequest(r, r.URL.Query(), parts.SignedHeaders, payloadHash, o.EscapedPathSigning)

	// Build the string to sign
	stringToSign := fmt.Sprintf("%s\n%s\n%s\n%s",
		sigV4Algorithm,
		amzDate,
		parts.credentialStr,
		hashSHA256([]byte(canonicalReq)),
	)

	// Compute the signature
	computedSignature := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))

	// Compare signatures (constant-time comparison)
	if !hmac.Equal([]byte(computedSignature), []byte(parts.Signature)) {
		o.warnf("SigV4 signature mismatch for access key ID %q, request %s %s",
			parts.AccessKeyID, r.Method, r.URL.Path)
		return r, nil, nil, authErr("SignatureDoesNotMatch",
			"The request signature we calculated does not match the signature you provided. "+
				"Check your AWS Secret Access Key and signing method.")
	}

	if o.StreamingBody {
		r = r.WithContext(WithSigV4(r.Context(), &SigV4Info{
			SigningKey: signingKey, AmzDate: amzDate, Scope: parts.credentialStr,
			Signature: parts.Signature, PayloadHash: payloadHash,
		}))
	}
	return r, cred, identity, nil
}

// checkScope validates the service and region of the credential scope.
func (o AuthOptions) checkScope(r *http.Request, parts *sigV4Components) error {
	if parts.Service != o.Service && !containsString(o.AdditionalServices, parts.Service) {
		o.warnf("SigV4 service mismatch: expected %q, got %q for request %s %s",
			o.Service, parts.Service, r.Method, r.URL.Path)
		return authErr("InvalidSignatureException",
			fmt.Sprintf("Credential should be scoped to service %q, but got %q", o.Service, parts.Service))
	}
	if o.ExpectedRegion != "" && parts.Region != o.ExpectedRegion {
		o.warnf("SigV4 region mismatch: expected %q, got %q for request %s %s",
			o.ExpectedRegion, parts.Region, r.Method, r.URL.Path)
		return authErr("InvalidSignatureException",
			fmt.Sprintf("Credential should be scoped to region %q, but got %q", o.ExpectedRegion, parts.Region))
	}
	return nil
}

// resolveSigningKey looks up the credential (or its OpenIAM signing key) of
// the access key in the credential scope. OpenIAM rejections are returned as
// is (*AuthError, or a transport error when OpenIAM is unavailable).
func (o AuthOptions) resolveSigningKey(r *http.Request, parts *sigV4Components) (key []byte, cred *credentials.Credential, id *iampolicy.Identity, err error) {
	if o.IAM != nil {
		key, id, err := o.IAM.SigningKey(r.Context(), parts.AccessKeyID, sessionToken(r), parts.Date, parts.Region, parts.Service)
		if err != nil {
			var ae *AuthError
			if errors.As(err, &ae) {
				o.warnf("OpenIAM rejected access key ID %q for request %s %s: %s", parts.AccessKeyID, r.Method, r.URL.Path, ae.Code)
			}
			return nil, nil, nil, err
		}
		return key, nil, id, nil
	}
	cred, err = o.CredStore.GetByAccessKeyID(parts.AccessKeyID)
	if err != nil {
		o.warnf("invalid access key ID %q for request %s %s", parts.AccessKeyID, r.Method, r.URL.Path)
		return nil, nil, nil, authErr("InvalidClientTokenId",
			"The AWS Access Key Id you provided does not exist in our records.")
	}
	return deriveSigningKey(cred.SecretAccessKey, parts.Date, parts.Region, parts.Service), cred, nil, nil
}

// payloadHash returns the payload hash of the canonical request. Without
// StreamingBody the body is read (bounded by MaxBodyBytes) and restored; a
// client-supplied X-Amz-Content-Sha256 must match it. With StreamingBody the
// header is the payload hash and the body stays unread (see
// AuthOptions.StreamingBody).
func (o AuthOptions) payloadHash(r *http.Request, accessKeyID string) (string, error) {
	header := r.Header.Get("X-Amz-Content-Sha256")
	if o.StreamingBody {
		switch {
		case header == "":
			return "", authErr("InvalidRequest", "Missing required header for this request: x-amz-content-sha256")
		case isHexSHA256(header):
			r.Body = &verifyingBody{r: r.Body, h: sha256.New(), want: header}
		case header == UnsignedPayload || strings.HasPrefix(header, "STREAMING-"):
		default:
			return "", authErr("InvalidArgument", "x-amz-content-sha256 must be UNSIGNED-PAYLOAD, a STREAMING-* value or a valid sha256 value.")
		}
		return header, nil
	}

	limit := o.MaxBodyBytes
	if limit <= 0 {
		limit = maxBodySize
	}
	var bodyBytes []byte
	if r.Body != nil {
		var err error
		bodyBytes, err = io.ReadAll(io.LimitReader(r.Body, limit))
		if err != nil {
			o.warnf("failed to read body for SigV4 verification: %v", err)
			return "", authErr("InternalError", "Failed to read request body for signature verification.")
		}
	}
	// Restore the body so the downstream handler can read it.
	r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	actual := hashSHA256(bodyBytes)
	if header != "" && header != actual {
		// The header must match the body: this prevents body tampering.
		o.warnf("X-Amz-Content-Sha256 mismatch for access key ID %q, request %s %s",
			accessKeyID, r.Method, r.URL.Path)
		return "", authErr("XAmzContentSHA256Mismatch",
			"The provided 'x-amz-content-sha256' header does not match the SHA256 hash of the request body.")
	}
	return actual, nil
}

// verifyingBody checks the SHA-256 of a streamed body against the signed
// X-Amz-Content-Sha256 value when it reaches EOF.
type verifyingBody struct {
	r    io.ReadCloser
	h    hash.Hash
	want string
	err  error
}

func (b *verifyingBody) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	n, err := b.r.Read(p)
	b.h.Write(p[:n])
	if err == io.EOF && hex.EncodeToString(b.h.Sum(nil)) != b.want {
		b.err = ErrContentSHA256Mismatch
		return n, b.err
	}
	return n, err
}

func (b *verifyingBody) Close() error { return b.r.Close() }

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// presignMaxExpires is the longest validity of a presigned URL (7 days).
const presignMaxExpires = 7 * 24 * 60 * 60

// verifyPresigned verifies SigV4 query-string authentication
// (checkPresigned) and serves the request.
func (o AuthOptions) verifyPresigned(w http.ResponseWriter, r *http.Request, next http.Handler) {
	r, cred, identity, err := o.checkPresigned(r)
	if err != nil {
		o.writeVerifyError(w, r, err)
		return
	}
	o.serveAuthenticated(w, r, next, cred, identity)
}

// checkPresigned verifies SigV4 query-string authentication (presigned
// URLs). The payload is not signed (UNSIGNED-PAYLOAD) unless the URL carries
// X-Amz-Content-Sha256.
func (o AuthOptions) checkPresigned(r *http.Request) (*http.Request, *credentials.Credential, *iampolicy.Identity, error) {
	q := r.URL.Query()
	if q.Get("X-Amz-Algorithm") != sigV4Algorithm {
		return r, nil, nil, authErr("AuthorizationQueryParametersError", "X-Amz-Algorithm only supports \"AWS4-HMAC-SHA256\"")
	}
	credential, amzDate, signedHeaders, signature := q.Get("X-Amz-Credential"), q.Get("X-Amz-Date"), q.Get("X-Amz-SignedHeaders"), q.Get("X-Amz-Signature")
	expires, err := strconv.Atoi(q.Get("X-Amz-Expires"))
	if credential == "" || amzDate == "" || signedHeaders == "" || signature == "" || err != nil {
		return r, nil, nil, authErr("AuthorizationQueryParametersError",
			"Query-string authentication version 4 requires the X-Amz-Algorithm, X-Amz-Credential, X-Amz-Signature, X-Amz-Date, X-Amz-SignedHeaders, and X-Amz-Expires parameters.")
	}
	if expires < 1 || expires > presignMaxExpires {
		return r, nil, nil, authErr("AuthorizationQueryParametersError", "X-Amz-Expires must be between 1 and 604800 seconds.")
	}
	parts, err := parseSigV4AuthHeader(fmt.Sprintf("%s Credential=%s, SignedHeaders=%s, Signature=%s", sigV4Algorithm, credential, signedHeaders, signature))
	if err != nil {
		return r, nil, nil, authErr("AuthorizationQueryParametersError", err.Error())
	}
	if err := o.checkScope(r, parts); err != nil {
		return r, nil, nil, err
	}
	signedAt, err := time.Parse(amzDateFormat, amzDate)
	if err != nil || amzDate[:8] != parts.Date {
		return r, nil, nil, authErr("AuthorizationQueryParametersError", "X-Amz-Date must be in ISO8601 basic format and match the credential scope date.")
	}
	now := time.Now()
	if signedAt.After(now.Add(maxClockSkew)) {
		return r, nil, nil, authErr("AccessDenied", "Request is not valid yet.")
	}
	if now.After(signedAt.Add(time.Duration(expires) * time.Second)) {
		o.warnf("expired presigned URL for access key ID %q, request %s %s", parts.AccessKeyID, r.Method, r.URL.Path)
		return r, nil, nil, authErr("AccessDenied", "Request has expired.")
	}
	if !containsString(strings.Split(strings.ToLower(signedHeaders), ";"), "host") {
		return r, nil, nil, authErr("InvalidSignatureException", `Header "host" must be included in SignedHeaders.`)
	}

	signingKey, cred, identity, err := o.resolveSigningKey(r, parts)
	if err != nil {
		return r, nil, nil, err
	}
	payloadHash := UnsignedPayload
	if v := q.Get("X-Amz-Content-Sha256"); v != "" {
		payloadHash = v
	}
	unsigned := url.Values{}
	for k, v := range q {
		if k != "X-Amz-Signature" {
			unsigned[k] = v
		}
	}
	canonicalReq := buildCanonicalRequest(r, unsigned, parts.SignedHeaders, payloadHash, o.EscapedPathSigning)
	stringToSign := fmt.Sprintf("%s\n%s\n%s\n%s", sigV4Algorithm, amzDate, parts.credentialStr, hashSHA256([]byte(canonicalReq)))
	computed := hex.EncodeToString(hmacSHA256(signingKey, []byte(stringToSign)))
	if !hmac.Equal([]byte(computed), []byte(parts.Signature)) {
		o.warnf("presigned URL signature mismatch for access key ID %q, request %s %s",
			parts.AccessKeyID, r.Method, r.URL.Path)
		return r, nil, nil, authErr("SignatureDoesNotMatch",
			"The request signature we calculated does not match the signature you provided. "+
				"Check your key and signing method.")
	}
	if o.StreamingBody {
		r = r.WithContext(WithSigV4(r.Context(), &SigV4Info{
			SigningKey: signingKey, AmzDate: amzDate, Scope: parts.credentialStr,
			Signature: parts.Signature, PayloadHash: payloadHash, Presigned: true,
		}))
	}
	return r, cred, identity, nil
}

func containsString(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// parseSigV4AuthHeader parses an AWS SigV4 Authorization header.
// Expected format:
//
//	AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/<service>/aws4_request, SignedHeaders=content-type;host;x-amz-date, Signature=fe5f80f77d5fa3beca0340968c5a...
func parseSigV4AuthHeader(header string) (*sigV4Components, error) {
	header = strings.TrimSpace(header)

	if !strings.HasPrefix(header, sigV4Algorithm+" ") {
		return nil, fmt.Errorf("authorization header must start with %s", sigV4Algorithm)
	}
	header = strings.TrimPrefix(header, sigV4Algorithm+" ")

	// Split into components by comma
	var credential, signedHeaders, signature string
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		switch {
		case strings.HasPrefix(part, "Credential="):
			credential = strings.TrimPrefix(part, "Credential=")
		case strings.HasPrefix(part, "SignedHeaders="):
			signedHeaders = strings.TrimPrefix(part, "SignedHeaders=")
		case strings.HasPrefix(part, "Signature="):
			signature = strings.TrimPrefix(part, "Signature=")
		}
	}

	if credential == "" || signedHeaders == "" || signature == "" {
		return nil, fmt.Errorf("authorization header is missing required components (Credential, SignedHeaders, Signature)")
	}

	// Parse credential scope: date/region/service/aws4_request
	credParts := strings.Split(credential, "/")
	if len(credParts) != 5 {
		return nil, fmt.Errorf("invalid credential scope: expected 5 parts, got %d", len(credParts))
	}
	if credParts[4] != "aws4_request" {
		return nil, fmt.Errorf("invalid credential scope: must end with aws4_request, got %q", credParts[4])
	}

	return &sigV4Components{
		AccessKeyID:   credParts[0],
		Date:          credParts[1],
		Region:        credParts[2],
		Service:       credParts[3],
		SignedHeaders: signedHeaders,
		Signature:     signature,
		credentialStr: fmt.Sprintf("%s/%s/%s/%s", credParts[1], credParts[2], credParts[3], credParts[4]),
	}, nil
}

// buildCanonicalRequest constructs the AWS SigV4 canonical request.
// Format:
//
//	<HTTPMethod>\n
//	<CanonicalURI>\n
//	<CanonicalQueryString>\n
//	<CanonicalHeaders>\n
//	<SignedHeaders>\n
//	<HashedPayload>
func buildCanonicalRequest(r *http.Request, query url.Values, signedHeaders, payloadHash string, escapedPath bool) string {
	// 1. HTTP Method
	method := r.Method

	// 2. Canonical URI — the URI-encoded path (without query string).
	path := r.URL.Path
	if escapedPath {
		path = r.URL.EscapedPath()
	}
	canonicalURI := canonicalURIPath(path)

	// 3. Canonical query string — sorted by key, URI-encoded.
	canonicalQuery := canonicalQueryString(query)

	// 4. Canonical headers — sorted by lowercase header name, trimmed values.
	canonicalHeaders, signedHeadersList := canonicalHeaders(r, signedHeaders)

	// 5. Signed headers — semicolon-separated lowercase header names.
	signedHeadersStr := strings.Join(signedHeadersList, ";")

	// 6. Payload hash
	return fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s",
		method,
		canonicalURI,
		canonicalQuery,
		canonicalHeaders,
		signedHeadersStr,
		payloadHash,
	)
}

// canonicalURIPath returns the URI-encoded path component.
// AWS uses RFC 3986 encoding. The path "/" is returned as "/".
func canonicalURIPath(path string) string {
	if path == "" {
		return "/"
	}
	// URI-encode each path segment, preserving slashes.
	segments := strings.Split(path, "/")
	for i, seg := range segments {
		segments[i] = encodeURI(seg)
	}
	return strings.Join(segments, "/")
}

// canonicalQueryString builds the canonical query string for SigV4.
// Parameters are sorted by key name, then by value. Both keys and values
// are URI-encoded.
func canonicalQueryString(values url.Values) string {
	if len(values) == 0 {
		return ""
	}

	// Collect all key-value pairs (a key can have multiple values)
	type kv struct {
		key, val string
	}
	var pairs []kv
	for key, vals := range values {
		for _, val := range vals {
			pairs = append(pairs, kv{encodeURI(key), encodeURI(val)})
		}
	}

	// Sort by key, then by value
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].key != pairs[j].key {
			return pairs[i].key < pairs[j].key
		}
		return pairs[i].val < pairs[j].val
	})

	// Build the query string
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(p.key)
		b.WriteByte('=')
		b.WriteString(p.val)
	}
	return b.String()
}

// canonicalHeaders builds the canonical headers string and returns it
// along with the sorted list of signed header names.
func canonicalHeaders(r *http.Request, signedHeaders string) (canonical string, headerNames []string) {
	// Parse the signed headers list
	signedList := strings.Split(signedHeaders, ";")
	sort.Strings(signedList)

	var b strings.Builder
	for _, name := range signedList {
		name = strings.ToLower(strings.TrimSpace(name))
		headerNames = append(headerNames, name)
		b.WriteString(name)
		b.WriteByte(':')
		// Get all values for this header, trim whitespace, join with commas
		values := r.Header.Values(name)
		if len(values) == 0 {
			// Some headers like "host" might not be in r.Header — get from r.Host
			if name == "host" && r.Host != "" {
				b.WriteString(strings.TrimSpace(r.Host))
			}
		} else {
			// Trim each value and join with commas
			trimmed := make([]string, len(values))
			for i, v := range values {
				trimmed[i] = strings.TrimSpace(v)
			}
			b.WriteString(strings.Join(trimmed, ","))
		}
		b.WriteByte('\n')
	}

	return b.String(), headerNames
}

// deriveSigningKey computes the AWS SigV4 signing key (see
// credentials.DeriveSigningKey).
func deriveSigningKey(secret, date, region, service string) []byte {
	return credentials.DeriveSigningKey(secret, date, region, service)
}

// ---------------------------------------------------------------------------
// Crypto helpers
// ---------------------------------------------------------------------------

// hashSHA256 returns the hex-encoded SHA-256 hash of the input.
func hashSHA256(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// hmacSHA256 returns the HMAC-SHA256 of data using key.
func hmacSHA256(key, data []byte) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(data)
	return h.Sum(nil)
}

// encodeURI URI-encodes a string per RFC 3986.
// Unreserved characters: A-Z a-z 0-9 - _ . ~
// Everything else is percent-encoded.
func encodeURI(s string) string {
	var b strings.Builder
	for _, c := range s {
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteRune(c)
		} else {
			// Percent-encode the UTF-8 bytes
			for _, b2 := range []byte(string(c)) {
				fmt.Fprintf(&b, "%%%02X", b2)
			}
		}
	}
	return b.String()
}
