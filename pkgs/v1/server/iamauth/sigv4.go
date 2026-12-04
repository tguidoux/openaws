package iamauth

import (
	"net/http"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// SessionTokenHeader carries the session token of temporary credentials next
// to an API key, basic auth or bearer credential (the SigV4 header name).
const SessionTokenHeader = "X-Amz-Security-Token"

// SigV4Verifier verifies SigV4-signed requests of routes that live outside
// the service's API middleware (metric intakes, query APIs, registries), so
// they accept the same credentials as the AWS API: long-term access keys and
// temporary STS credentials (access key, secret and X-Amz-Security-Token)
// from AssumeRole, AssumeRoleWithWebIdentity (IRSA, pod identity), ... The
// signature checks are the ones of the API middleware
// (middleware.VerifyRequest): credential scope, replay window, payload hash.
// With OpenIAM, the session's expiry, the role's policies, session policies
// and the role's account apply exactly as on the API.
type SigV4Verifier struct {
	// Services are the accepted SigV4 signing names; the first one is the
	// service's own ("monitoring"), the others aliases ("aps").
	Services []string
	// Region is the expected credential scope region (empty: any).
	Region string
	// Credentials authenticates access keys when OpenIAM is not enforced.
	Credentials credentials.CredentialStore
	// IAM authenticates (temporary) access keys with OpenIAM and authorizes
	// the action. Nil or disabled: Credentials is used and every action of
	// an authenticated caller is allowed.
	IAM *Enforcement
	// AllowPresigned also accepts SigV4 query-string authentication.
	AllowPresigned bool
	// StreamingBody leaves the body unread: the payload hash is the signed
	// X-Amz-Content-Sha256 header (UNSIGNED-PAYLOAD for gRPC).
	StreamingBody bool
	// MaxBodyBytes bounds the body read to verify the payload hash
	// (default 1 MiB).
	MaxBodyBytes int64
	Log          logger.LoggerInterface
}

// Caller is the principal of a verified request: a local credential, or an
// OpenIAM identity (user, root or assumed role).
type Caller struct {
	Credential *credentials.Credential
	Identity   *iampolicy.Identity
}

// Account returns the caller's account, or fallback when it has none.
func (c *Caller) Account(fallback string) string {
	switch {
	case c == nil:
	case c.Identity != nil && c.Identity.Account != "":
		return c.Identity.Account
	case c.Credential != nil && c.Credential.AccountID != "":
		return c.Credential.AccountID
	}
	return fallback
}

// Enabled reports whether requests can be verified (a credential store or
// OpenIAM is configured).
func (v *SigV4Verifier) Enabled() bool {
	return v != nil && len(v.Services) > 0 && (v.Credentials != nil || v.IAM.Enabled())
}

// Verify checks the SigV4 signature of r and, with OpenIAM, authorizes
// action (without the service prefix) on resources for the caller. It
// returns the request to serve (body restored; the identity is stored in its
// context) and the caller. Errors of type *middleware.AuthError are client
// failures (bad signature, expired token, access denied); other errors mean
// OpenIAM is unavailable.
func (v *SigV4Verifier) Verify(r *http.Request, action string, resources []Resource, extra iampolicy.Context) (*http.Request, *Caller, error) {
	if !v.Enabled() {
		return r, nil, &middleware.AuthError{Code: "InvalidClientTokenId", Message: "SigV4 authentication is not configured."}
	}
	opts := middleware.AuthOptions{
		CredStore:          v.Credentials,
		Service:            v.Services[0],
		AdditionalServices: v.Services[1:],
		ExpectedRegion:     v.Region,
		StrictSigV4Checks:  true,
		AllowPresignedURLs: v.AllowPresigned,
		StreamingBody:      v.StreamingBody,
		MaxBodyBytes:       v.MaxBodyBytes,
		Log:                v.Log,
	}
	if v.IAM.Enabled() {
		opts.CredStore = nil
		opts.IAM = v.IAM.Resolver
	}
	served, cred, id, err := middleware.VerifyRequest(r, opts)
	if err != nil {
		return r, nil, err
	}
	caller := &Caller{Credential: cred, Identity: id}
	if id == nil {
		return served, caller, nil
	}
	served = served.WithContext(iampolicy.WithIdentity(served.Context(), id))
	if action != "" {
		if err := v.IAM.authorizer.Check(served, id, action, resources, extra); err != nil {
			return served, caller, err
		}
	}
	return served, caller, nil
}
