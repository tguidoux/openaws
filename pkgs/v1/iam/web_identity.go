package iam

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// AssumeRoleWithWebIdentityInput is the input of AssumeRoleWithWebIdentity.
type AssumeRoleWithWebIdentityInput struct {
	RoleArn          string
	RoleSessionName  string
	WebIdentityToken string
	DurationSeconds  int
	Policy           string
	PolicyArns       []string
}

// WebIdentityRole is the result of AssumeRoleWithWebIdentity.
type WebIdentityRole struct {
	AssumedRole
	// SubjectFromWebIdentityToken is the sub claim of the token.
	SubjectFromWebIdentityToken string
	// Provider is the issuer of the token (without https://).
	Provider string
	// Audience is the audience of the token that matched the provider.
	Audience string
}

// AssumeRoleWithWebIdentity exchanges an OIDC token (a Kubernetes
// ServiceAccount token, ...) for temporary credentials of a role. The call
// is unauthenticated: the token must be signed by a registered OIDC
// provider and the role trust policy must allow the provider (Federated
// principal) with its conditions on the token claims.
func (e *Engine) AssumeRoleWithWebIdentity(ctx context.Context, in AssumeRoleWithWebIdentityInput, reqCtx iampolicy.Context) (*WebIdentityRole, error) {
	if l := len(in.RoleSessionName); l < 2 || l > 64 || !nameRe.MatchString(in.RoleSessionName) {
		return nil, errValidation("RoleSessionName must be 2-64 characters of [\\w+=,.@-]")
	}
	if l := len(in.WebIdentityToken); l < 4 || l > maxWebIdentityTokenSize {
		return nil, errValidation("WebIdentityToken must be 4-%d characters", maxWebIdentityTokenSize)
	}
	token, err := parseWebIdentityToken(in.WebIdentityToken)
	if err != nil {
		return nil, err
	}
	provider, err := e.providerForIssuer(token.claims.Iss)
	if err != nil {
		return nil, err
	}
	signingKey, err := e.signingKey(ctx, provider, token.header.Kid)
	if err != nil {
		return nil, err
	}
	if err := token.verifySignature(signingKey); err != nil {
		return nil, err
	}
	claims, err := token.validateClaims(provider, e.opts.Now())
	if err != nil {
		return nil, err
	}
	if !e.webIdentity.allow(provider.Arn+"|"+claims.Subject, e.opts.Now()) {
		return nil, newError(http.StatusBadRequest, "Throttling", "Rate exceeded")
	}
	audience := ""
	for _, a := range claims.Audience {
		if containsString(provider.ClientIDList, a) {
			audience = a
			break
		}
	}

	c := iampolicy.Context{}
	for k, v := range reqCtx {
		c[k] = v
	}
	for k, v := range webIdentityContext(provider, claims, audience) {
		c[k] = v
	}
	c.Set("sts:RoleSessionName", in.RoleSessionName)

	const action = "sts:AssumeRoleWithWebIdentity"
	name := in.RoleArn[strings.LastIndex(in.RoleArn, "/")+1:]
	var out *WebIdentityRole
	err = e.store.Update(func(tx kv.Tx) error {
		role, err := loadRole(tx, name)
		if err != nil || role.Arn != in.RoleArn {
			return ErrAccessDenied("Not authorized to perform %s", action)
		}
		duration := in.DurationSeconds
		if duration == 0 {
			duration = 3600
		}
		if duration < 900 || duration > role.MaxSessionDuration {
			return errValidation("The requested DurationSeconds exceeds the MaxSessionDuration set for this role (900-%d).", role.MaxSessionDuration)
		}
		trust, err := iampolicy.Parse(role.AssumeRolePolicyDocument, iampolicy.ResourcePolicy)
		if err != nil {
			return err
		}
		res := iampolicy.Evaluate(iampolicy.Request{
			Principal: iampolicy.Caller{Federated: provider.Arn}, Action: action, Resource: role.Arn, Context: c,
			ResourceAccount: e.opts.AccountID, RequireResourcePolicy: true,
		}, iampolicy.Policies{Resource: trust})
		if !res.Allowed() {
			return ErrAccessDenied("Not authorized to perform %s", action)
		}

		sessionPolicies, err := e.sessionPolicies(tx, in.Policy, in.PolicyArns)
		if err != nil {
			return err
		}
		creds, err := e.newSession(tx, &Session{
			Kind: iampolicy.TypeAssumedRole, RoleName: role.RoleName, SessionName: in.RoleSessionName,
			SessionPolicy: sessionPolicies,
		}, time.Duration(duration)*time.Second)
		if err != nil {
			return err
		}
		now := e.now()
		role.LastUsedDate, role.LastUsedRegion = &now, e.opts.Region
		if err := kv.PutJSON(tx, bucketRoles, key(role.RoleName), role); err != nil {
			return err
		}
		out = &WebIdentityRole{
			AssumedRole: AssumedRole{
				Credentials: creds, AssumedRoleArn: e.assumedRoleARN(role.RoleName, in.RoleSessionName),
				AssumedRoleID: role.RoleID + ":" + in.RoleSessionName, PackedPolicySize: packedSize(sessionPolicies),
			},
			SubjectFromWebIdentityToken: claims.Subject, Provider: provider.Url, Audience: audience,
		}
		return nil
	})
	return out, err
}

// webIdentityContext returns the condition keys AWS sets for a web identity
// call (<issuer>:sub, :aud, :oaud, :amr, aws:FederatedProvider), plus the
// openaws Kubernetes convenience keys <issuer>:kubernetes.io/namespace and
// <issuer>:kubernetes.io/serviceaccount/name.
func webIdentityContext(p *OIDCProvider, claims *webIdentityClaims, audience string) iampolicy.Context {
	c := iampolicy.Context{}
	prefix := p.Url + ":"
	c.Set(prefix+"sub", claims.Subject)
	c.Set(prefix+"aud", audience)
	c.SetMulti(prefix+"oaud", claims.Audience)
	if len(claims.AMR) > 0 {
		c.SetMulti(prefix+"amr", claims.AMR)
	}
	if claims.Namespace != "" {
		c.Set(prefix+"kubernetes.io/namespace", claims.Namespace)
	}
	if claims.ServiceAccount != "" {
		c.Set(prefix+"kubernetes.io/serviceaccount/name", claims.ServiceAccount)
	}
	c.Set("aws:FederatedProvider", p.Arn)
	c.Set("aws:PrincipalType", "WebIdentityUser")
	return c
}

// rateLimiter is a sliding-window limiter keyed by provider and subject.
type rateLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string][]time.Time
}

func (l *rateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-l.window)
	if len(l.hits) > 10000 {
		for k, times := range l.hits {
			if len(times) == 0 || !times[len(times)-1].After(cutoff) {
				delete(l.hits, k)
			}
		}
	}
	times := l.hits[key]
	kept := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= l.limit {
		l.hits[key] = kept
		return false
	}
	l.hits[key] = append(kept, now)
	return true
}
