package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"

	"github.com/tguidoux/openaws/apps/go/ecr/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/ecr"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// registryAuthenticator authenticates the caller of /v2/ requests from the
// access key its ECR authorization token is bound to:
//   - with OpenIAM, the access key (and session token) is resolved by
//     OpenIAM on every request and each request is authorized as
//     ecr:<Action> on the repository ARN, with the repository policy and
//     tags, exactly like the ECR JSON API (iam_authorizer.go);
//   - without OpenIAM, the access key must still exist in the local
//     credential store and every action is allowed (as for the JSON API).
type registryAuthenticator struct {
	engine    *ecr.Engine
	credStore credentials.CredentialStore
	iam       *iamauth.Enforcement
	region    string
}

// newRegistryAuthenticator returns the /v2/ authenticator, or nil when
// authentication is disabled (any valid token is accepted).
func newRegistryAuthenticator(engine *ecr.Engine, credStore credentials.CredentialStore, iam *iamauth.Enforcement, region string, authEnabled bool) handlers.RegistryAuthenticator {
	if !authEnabled {
		return nil
	}
	return &registryAuthenticator{engine: engine, credStore: credStore, iam: iam, region: region}
}

// Authenticate implements handlers.RegistryAuthenticator.
func (a *registryAuthenticator) Authenticate(r *http.Request, claims *ecr.AuthorizationClaims) (handlers.RegistryPrincipal, error) {
	if !a.iam.Enabled() {
		if _, err := a.credStore.GetByAccessKeyID(claims.AccessKeyID); err != nil {
			return nil, fmt.Errorf("access key %q no longer exists", claims.AccessKeyID)
		}
		return handlers.AllowAllPrincipal(), nil
	}
	id, err := a.iam.ResolveIdentity(r.Context(), claims.AccessKeyID, claims.SessionToken, a.region, signingName)
	if err != nil {
		var ae *middleware.AuthError
		if errors.As(err, &ae) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", handlers.ErrRegistryUnavailable, err)
	}
	return &iamRegistryPrincipal{auth: a, id: id}, nil
}

// iamRegistryPrincipal authorizes registry requests with OpenIAM.
type iamRegistryPrincipal struct {
	auth *registryAuthenticator
	id   *iampolicy.Identity
}

// Authorize implements handlers.RegistryPrincipal.
func (p *iamRegistryPrincipal) Authorize(r *http.Request, action, repository string) error {
	var resources []iamauth.Resource
	if repository != "" {
		resources = []iamauth.Resource{repositoryResource(r, p.auth.engine, repository)}
	}
	return p.auth.iam.CheckIdentity(r, p.id, action, resources, nil)
}

// keyAuthenticator checks the access key and secret of registry HTTP Basic
// logins (registryBasicAuth), with the session token of temporary
// credentials: with OpenIAM, OpenIAM authenticates them like the secret of
// any SigV4 request (expiry and role policies apply); without it, the local
// credential store (long-term keys only).
type keyAuthenticator struct {
	credStore credentials.CredentialStore
	iam       *iamauth.Enforcement
}

func newKeyAuthenticator(credStore credentials.CredentialStore, iam *iamauth.Enforcement, enabled bool) handlers.KeyAuthenticator {
	if !enabled {
		return nil
	}
	return &keyAuthenticator{credStore: credStore, iam: iam}
}

func (a *keyAuthenticator) AuthenticateKey(ctx context.Context, accessKeyID, secret, sessionToken string) error {
	if a.iam.Enabled() {
		_, err := a.iam.Resolver.AuthenticateSecret(ctx, accessKeyID, secret, sessionToken)
		return err
	}
	if sessionToken != "" {
		return fmt.Errorf("temporary credentials (session token) require OpenIAM")
	}
	cred, err := a.credStore.GetByAccessKeyID(accessKeyID)
	if err != nil {
		return fmt.Errorf("unknown access key %q", accessKeyID)
	}
	if subtle.ConstantTimeCompare([]byte(cred.SecretAccessKey), []byte(secret)) != 1 {
		return fmt.Errorf("invalid secret for access key %q", accessKeyID)
	}
	return nil
}
