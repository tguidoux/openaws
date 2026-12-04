package iamauth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

// UIOptions describe the web UI of a service for UIAuth.
type UIOptions struct {
	// Service is the service name ("sqs"); Title its display name.
	Service string
	Title   string
	// AuthEnabled is auth.enabled: when false the API is unauthenticated
	// and so is the UI.
	AuthEnabled bool
	// Tokens are the shared openaws tokens the console proxies the UI with
	// (console.Integration.UITokens: openaws.token and openaws.console.token).
	Tokens []string
	// AllowedHosts restricts the Host header of UI requests (ui.allowedHosts).
	AllowedHosts []string
	// Credentials is the service's local credential store, used to sign in
	// when OpenIAM is not enforced.
	Credentials credentials.CredentialStore
	// IAM is the service's OpenIAM enforcement (nil when not enforced).
	IAM *Enforcement
	// ExtraServices are other IAM service prefixes the UI acts on (SSM
	// decrypts SecureStrings with "kms").
	ExtraServices []string
	Log           logger.LoggerInterface
}

// UIAuth returns the sign-in configuration of a service web UI:
//   - auth disabled: the UI is open, like the API;
//   - OpenIAM enforced: OpenIAM access keys whose principal is allowed every
//     action of the service (see UIAuthenticator); the UI is marked
//     IAMManaged, so its Credentials page explains that the service's own
//     keys are not used;
//   - otherwise: the access keys of the local credential store.
//
// The openaws console always signs in with the shared token.
func UIAuth(o UIOptions) ui.Auth {
	a := ui.Auth{
		Service: o.Service, Title: o.Title, Open: !o.AuthEnabled,
		Tokens: o.Tokens, AllowedHosts: o.AllowedHosts, Log: o.Log,
	}
	if o.IAM.Enabled() {
		a.IAMManaged = true
		services := append([]string{o.IAM.authorizer.Service}, o.ExtraServices...)
		a.Authenticate = UIAuthenticator(o.IAM.Resolver, o.IAM.authorizer.Account, services...)
	} else {
		a.Authenticate = ui.CredentialStoreAuthenticator(o.Credentials)
	}
	return a
}

// UIAuthenticator signs in to a web UI with access keys resolved by OpenIAM,
// including temporary credentials (with the session token of the sign-in
// form, see ui.SessionToken): expiry, role and session policies apply.
// The UI calls the service engine directly with full rights, so only
// principals allowed every action of each service on every resource
// ("<service>:*" on "*", e.g. AdministratorAccess or AmazonSQSFullAccess)
// and with no Deny statement on those services may sign in. Root principals
// may also manage root access keys.
func UIAuthenticator(resolver middleware.KeyResolver, account string, services ...string) ui.Authenticator {
	return func(ctx context.Context, r *http.Request, accessKeyID, secret string) (ui.Principal, error) {
		sessionToken := ui.SessionToken(r)
		id, err := resolver.AuthenticateSecret(ctx, accessKeyID, secret, sessionToken)
		if err != nil {
			var ae *middleware.AuthError
			if errors.As(err, &ae) {
				return ui.Principal{}, ui.ErrInvalidLogin
			}
			return ui.Principal{}, err
		}
		if id == nil {
			return ui.Principal{}, ui.ErrInvalidLogin
		}
		p := ui.Principal{Name: id.ARN, Root: id.Type == iampolicy.TypeRoot, Identity: id, SessionToken: sessionToken}
		if p.Root {
			return p, nil
		}
		for _, svc := range services {
			if err := checkFullAccess(r, id, account, svc); err != nil {
				return ui.Principal{}, err
			}
		}
		return p, nil
	}
}

// AuthorizeUI authorizes one action (without the service prefix) on
// resources for the principal signed in to a UI request, for pages that act
// on behalf of the user (approving a deployment). The identity is resolved
// again in the service's credential scope (region, signingService), so
// policy changes and deleted keys made since the sign-in apply (after the
// client cache delay). Requests without an OpenIAM identity (enforcement
// off, auth disabled, openaws console token, local keys) and root
// principals are allowed, as before.
func (e *Enforcement) AuthorizeUI(r *http.Request, region, signingService, action string, resources []Resource) error {
	if !e.Enabled() {
		return nil
	}
	p, ok := ui.PrincipalFromContext(r.Context())
	if !ok || p.Identity == nil || p.Root {
		return nil
	}
	id, err := e.ResolveIdentity(r.Context(), p.Identity.AccessKeyID, p.SessionToken, region, signingService)
	if err != nil {
		return err
	}
	if id == nil {
		return &middleware.AuthError{Code: "AccessDenied", Message: "the signed-in access key is no longer valid"}
	}
	return e.CheckIdentity(r, id, action, resources, nil)
}

// checkFullAccess requires an Allow of "<svc>:*" on "*" and no Deny
// statement that could apply to an action of svc.
func checkFullAccess(r *http.Request, id *iampolicy.Identity, account, svc string) error {
	pol, err := id.Compile()
	if err != nil {
		return fmt.Errorf("invalid policy attached to %s: %w", id.ARN, err)
	}
	action := svc + ":*"
	a := &Authorizer{Service: svc, Account: account}
	ctx := RequestContext(r, a.now())
	for k, v := range id.GlobalContext() {
		ctx[k] = v
	}
	ctx.Set("aws:ResourceAccount", account)
	res := iampolicy.Evaluate(iampolicy.Request{
		Principal: id.Caller(), Action: action, Resource: "*", ResourceAccount: account, Context: ctx,
	}, pol)
	if !res.Allowed() {
		return fmt.Errorf("%s is not allowed %s on every resource, which this UI requires", id.ARN, action)
	}
	docs := append(append([]*iampolicy.Document{}, pol.Identity...), pol.Session...)
	if pol.Boundary != nil {
		docs = append(docs, pol.Boundary)
	}
	for _, d := range docs {
		for _, s := range d.Statement {
			if s.Effect == iampolicy.Deny && denyCoversService(s, svc) {
				return fmt.Errorf("a Deny statement restricts %s for %s, so this UI (full access) is not allowed", action, id.ARN)
			}
		}
	}
	return nil
}

// denyCoversService reports whether a Deny statement may apply to some
// action of svc (conservatively, ignoring resources and conditions).
func denyCoversService(s iampolicy.Statement, svc string) bool {
	if len(s.Action) > 0 {
		for _, p := range s.Action {
			if patternMayMatchService(p, svc) {
				return true
			}
		}
		return false
	}
	// NotAction: the Deny applies to the service unless it excludes all of it.
	for _, p := range s.NotAction {
		if iampolicy.WildcardMatch(strings.ToLower(p), strings.ToLower(svc)+":*") {
			return false
		}
	}
	return true
}

func patternMayMatchService(pattern, svc string) bool {
	pattern = strings.ToLower(pattern)
	prefix, _, ok := strings.Cut(pattern, ":")
	if !ok {
		return iampolicy.WildcardMatch(pattern, strings.ToLower(svc)+":x")
	}
	return iampolicy.WildcardMatch(prefix, strings.ToLower(svc))
}
