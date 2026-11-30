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
	"io"
	"net/http"
	"net/url"
	"sort"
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

	// Log receives authentication warnings.
	Log logger.LoggerInterface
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

			authHeader := r.Header.Get("Authorization")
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

	if o.Authorize != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxBodySize))
		if err != nil {
			o.WriteError(w, "InternalError", "Failed to read request body.")
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if err := o.Authorize(r, body, id); err != nil {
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
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	next.ServeHTTP(w, r)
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

// verifySigV4 verifies an AWS Signature Version 4 request.
// The algorithm:
//  1. Parse the Authorization header to extract credential scope, signed headers, and signature.
//  2. Read the request body (for the payload hash) and restore it for downstream handlers.
//  3. Build the canonical request from method, URI, query string, headers, and payload hash.
//  4. Build the string-to-sign: algorithm + timestamp + scope + SHA256(canonical request).
//  5. Derive the signing key: HMAC chain using "AWS4" + secret, date, region, service, "aws4_request".
//  6. Compute the signature and compare with the provided one.
func (o AuthOptions) verifySigV4(w http.ResponseWriter, r *http.Request, next http.Handler) {
	// Parse the Authorization header
	parts, err := parseSigV4AuthHeader(r.Header.Get("Authorization"))
	if err != nil {
		o.WriteError(w, "IncompleteSignature", err.Error())
		o.Log.Warningf("failed to parse SigV4 header for request %s %s: %v", r.Method, r.URL.Path, err)
		return
	}

	// Validate the service name in the credential scope
	if parts.Service != o.Service && !containsString(o.AdditionalServices, parts.Service) {
		o.WriteError(w, "InvalidSignatureException",
			fmt.Sprintf("Credential should be scoped to service %q, but got %q", o.Service, parts.Service))
		o.Log.Warningf("SigV4 service mismatch: expected %q, got %q for request %s %s",
			o.Service, parts.Service, r.Method, r.URL.Path)
		return
	}

	// Validate the region in the credential scope
	if o.ExpectedRegion != "" && parts.Region != o.ExpectedRegion {
		o.WriteError(w, "InvalidSignatureException",
			fmt.Sprintf("Credential should be scoped to region %q, but got %q", o.ExpectedRegion, parts.Region))
		o.Log.Warningf("SigV4 region mismatch: expected %q, got %q for request %s %s",
			o.ExpectedRegion, parts.Region, r.Method, r.URL.Path)
		return
	}

	// Look up the credential (or its OpenIAM signing key) by Access Key ID.
	var cred *credentials.Credential
	var identity *iampolicy.Identity
	var signingKey []byte
	if o.IAM != nil {
		signingKey, identity, err = o.IAM.SigningKey(r.Context(), parts.AccessKeyID, sessionToken(r), parts.Date, parts.Region, parts.Service)
		if err != nil {
			o.writeResolverError(w, r, parts.AccessKeyID, err)
			return
		}
	} else {
		cred, err = o.CredStore.GetByAccessKeyID(parts.AccessKeyID)
		if err != nil {
			o.WriteError(w, "InvalidClientTokenId",
				"The AWS Access Key Id you provided does not exist in our records.")
			o.Log.Warningf("invalid access key ID %q for request %s %s", parts.AccessKeyID, r.Method, r.URL.Path)
			return
		}
		signingKey = deriveSigningKey(cred.SecretAccessKey, parts.Date, parts.Region, parts.Service)
	}

	// Read the request body for the payload hash, then restore it.
	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, maxBodySize))
	if err != nil {
		o.WriteError(w, "InternalError", "Failed to read request body for signature verification.")
		o.Log.Warningf("failed to read body for SigV4 verification: %v", err)
		return
	}
	// Restore the body so the downstream handler can read it.
	r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

	// The client may send X-Amz-Content-Sha256 header with the payload hash.
	// If present, use it; otherwise compute it from the body.
	payloadHash := r.Header.Get("X-Amz-Content-Sha256")
	if payloadHash == "" {
		payloadHash = hashSHA256(bodyBytes)
	} else {
		// When X-Amz-Content-Sha256 is present, verify that the actual body
		// hash matches the header value. This prevents body tampering.
		actualHash := hashSHA256(bodyBytes)
		if payloadHash != actualHash {
			o.WriteError(w, "XAmzContentSHA256Mismatch",
				"The provided 'x-amz-content-sha256' header does not match the SHA256 hash of the request body.")
			o.Log.Warningf("X-Amz-Content-Sha256 mismatch for access key ID %q, request %s %s",
				parts.AccessKeyID, r.Method, r.URL.Path)
			return
		}
	}

	amzDate := r.Header.Get("X-Amz-Date")
	if amzDate == "" {
		amzDate = r.Header.Get("Date")
	}

	// Strict request checks (SSM): bound replay of captured requests.
	if o.StrictSigV4Checks {
		signedAt, err := time.Parse(amzDateFormat, amzDate)
		if err != nil {
			o.WriteError(w, "IncompleteSignature", "X-Amz-Date must be in ISO8601 basic format (YYYYMMDDTHHMMSSZ).")
			o.Log.Warningf("invalid X-Amz-Date %q for request %s %s", amzDate, r.Method, r.URL.Path)
			return
		}
		if skew := time.Since(signedAt); skew > maxClockSkew || skew < -maxClockSkew {
			o.WriteError(w, "InvalidSignatureException",
				"Signature expired: request time is too far from the server time (max skew 15 minutes).")
			o.Log.Warningf("SigV4 clock skew %s for access key ID %q", skew, parts.AccessKeyID)
			return
		}
		if amzDate[:8] != parts.Date {
			o.WriteError(w, "InvalidSignatureException", "Credential scope date does not match X-Amz-Date.")
			o.Log.Warningf("SigV4 scope date %q does not match %q", parts.Date, amzDate)
			return
		}
		if missing := missingSignedHeaders(r, parts.SignedHeaders); missing != "" {
			o.WriteError(w, "InvalidSignatureException",
				fmt.Sprintf("Header %q must be included in SignedHeaders.", missing))
			o.Log.Warningf("SigV4 request does not sign %q", missing)
			return
		}
	}

	// Build the canonical request
	canonicalReq := buildCanonicalRequest(r, parts.SignedHeaders, payloadHash, o.EscapedPathSigning)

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
		o.WriteError(w, "SignatureDoesNotMatch",
			"The request signature we calculated does not match the signature you provided. "+
				"Check your AWS Secret Access Key and signing method.")
		o.Log.Warningf("SigV4 signature mismatch for access key ID %q, request %s %s",
			parts.AccessKeyID, r.Method, r.URL.Path)
		return
	}

	o.serveAuthenticated(w, r, next, cred, identity)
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
func buildCanonicalRequest(r *http.Request, signedHeaders, payloadHash string, escapedPath bool) string {
	// 1. HTTP Method
	method := r.Method

	// 2. Canonical URI — the URI-encoded path (without query string).
	path := r.URL.Path
	if escapedPath {
		path = r.URL.EscapedPath()
	}
	canonicalURI := canonicalURIPath(path)

	// 3. Canonical query string — sorted by key, URI-encoded.
	canonicalQuery := canonicalQueryString(r.URL.Query())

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
