package iampolicy

import (
	"fmt"
	"strings"
)

// Decisions returned by Evaluate (the names SimulatePrincipalPolicy uses).
const (
	DecisionAllowed      = "allowed"
	DecisionExplicitDeny = "explicitDeny"
	DecisionImplicitDeny = "implicitDeny"
)

// Caller identifies the principal making a request.
type Caller struct {
	// ARN is the caller ARN: arn:aws:iam::<acct>:user/<path><name>,
	// arn:aws:sts::<acct>:assumed-role/<role>/<session> or
	// arn:aws:iam::<acct>:root.
	ARN string
	// Account is the caller's account ID.
	Account string
	// RoleARN is the IAM role ARN of an assumed-role session (empty
	// otherwise); resource policies may name the role instead of the session.
	RoleARN string
	// Service is set when an AWS service principal calls
	// ("sqs.amazonaws.com").
	Service string
	// Federated is the identity provider ARN of a web identity federation
	// call (arn:aws:iam::<acct>:oidc-provider/<issuer>).
	Federated string
}

// IsRoot reports whether the principal is the account root user, which is
// allowed everything in its own account.
func (p Caller) IsRoot() bool {
	return strings.HasSuffix(p.ARN, ":root")
}

// Request is one authorization request.
type Request struct {
	Principal Caller
	// Action is "<service>:<Action>" (e.g. "sqs:SendMessage").
	Action string
	// Resource is the resource ARN ("*" for actions without a resource).
	Resource string
	// ResourceAccount is the account owning the resource. When it differs
	// from the principal's account, both an identity-based and a
	// resource-based Allow are required (cross-account access).
	ResourceAccount string
	// Context holds the condition keys of the request.
	Context Context
	// RequireResourcePolicy requires an Allow from the resource-based
	// policy, as for sts:AssumeRole where the role trust policy must always
	// allow the caller.
	RequireResourcePolicy bool
}

// Policies are the policies that apply to a request.
type Policies struct {
	// Identity are the identity-based policies of the principal (inline and
	// managed policies of the user, its groups, or the role).
	Identity []*Document
	// Boundary is the permissions boundary (nil when none).
	Boundary *Document
	// Session are the session policies passed to AssumeRole /
	// GetFederationToken (nil when none).
	Session []*Document
	// SessionRequired denies everything when Session is empty (federated
	// users get no permissions without a session policy).
	SessionRequired bool
	// Resource is the resource-based policy (SQS queue policy, ...).
	Resource *Document
}

// Result is the outcome of an evaluation.
type Result struct {
	// Decision is allowed, explicitDeny or implicitDeny.
	Decision string
	// Matched lists the statements that decided the result
	// ("<source>: <Sid or #index>").
	Matched []string
	// DeniedBy is the policy type that denied the request
	// (identity-based policy, permissions boundary, session policy or
	// resource-based policy), for error messages.
	DeniedBy string
}

// Policy types reported in Result.DeniedBy.
const (
	DeniedByIdentity = "identity-based policy"
	DeniedByBoundary = "permissions boundary"
	DeniedBySession  = "session policy"
	DeniedByResource = "resource-based policy"
)

// DenyMessage is the AWS AccessDenied message for a denied result.
func (r Result) DenyMessage(principalARN, action, resource string) string {
	by := r.DeniedBy
	if by == "" {
		by = DeniedByIdentity
	}
	reason := fmt.Sprintf("because no %s allows the %s action", by, action)
	if r.Decision == DecisionExplicitDeny {
		reason = "with an explicit deny in a " + by
	}
	return fmt.Sprintf("User: %s is not authorized to perform: %s on resource: %s %s", principalARN, action, resource, reason)
}

// Allowed reports whether the request is allowed.
func (r Result) Allowed() bool { return r.Decision == DecisionAllowed }

// statementResult accumulates the matches of a set of policies.
type statementResult struct {
	allow, deny bool
	// direct is set when a resource policy statement names the caller
	// itself (or "*"); statements naming only the caller's account delegate
	// to the account's identity-based policies.
	direct  bool
	allowBy []string
	denyBy  []string
}

// Evaluate applies the AWS policy evaluation logic:
//
//  1. An explicit Deny in any applicable policy denies the request.
//  2. The account root user is allowed everything in its own account.
//  3. Same account: an Allow from an identity-based policy (limited by the
//     permissions boundary and session policies) or from the resource-based
//     policy allows the request.
//  4. Cross account: both the identity-based side and the resource-based
//     policy must allow it.
//  5. RequireResourcePolicy (sts:AssumeRole): the resource policy must allow
//     the request; a grant to the caller's account also needs an
//     identity-based Allow.
//  6. Otherwise the request is implicitly denied.
func Evaluate(req Request, p Policies) Result {
	if req.Context == nil {
		req.Context = Context{}
	}
	if req.Resource == "" {
		req.Resource = "*"
	}

	identity := evalSet("identity", p.Identity, req, IdentityPolicy)
	var boundary, session, resource statementResult
	if p.Boundary != nil {
		boundary = evalSet("boundary", []*Document{p.Boundary}, req, IdentityPolicy)
	}
	if len(p.Session) > 0 {
		session = evalSet("session", p.Session, req, IdentityPolicy)
	}
	if p.Resource != nil {
		resource = evalSet("resource", []*Document{p.Resource}, req, ResourcePolicy)
	}

	var denied []string
	deniedBy := ""
	for i, r := range []statementResult{identity, boundary, session, resource} {
		if len(r.denyBy) > 0 && deniedBy == "" {
			deniedBy = []string{DeniedByIdentity, DeniedByBoundary, DeniedBySession, DeniedByResource}[i]
		}
		denied = append(denied, r.denyBy...)
	}
	if len(denied) > 0 {
		return Result{Decision: DecisionExplicitDeny, Matched: denied, DeniedBy: deniedBy}
	}

	crossAccount := req.ResourceAccount != "" && req.Principal.Account != "" && req.ResourceAccount != req.Principal.Account
	if req.Principal.IsRoot() && !crossAccount && !req.RequireResourcePolicy {
		return Result{Decision: DecisionAllowed, Matched: []string{"root"}}
	}

	sessionOK := len(p.Session) > 0 && session.allow
	if len(p.Session) == 0 {
		sessionOK = !p.SessionRequired
	}
	identityAllowed := identity.allow && (p.Boundary == nil || boundary.allow) && sessionOK
	if req.Principal.IsRoot() {
		identityAllowed = true
	}
	// A resource policy grant to the role (not the session) is still limited
	// by the session policies; a grant to the session ARN is not.
	resourceDirect := resource.direct && (sessionOK || resourceNamesSession(p.Resource, req))

	var allowed bool
	switch {
	case req.RequireResourcePolicy:
		allowed = resource.allow && (resourceDirect || identityAllowed)
	case crossAccount:
		allowed = identityAllowed && resource.allow
	default:
		allowed = identityAllowed || resourceDirect
	}
	resourceAllowed := resource.allow && (resourceDirect || identityAllowed)
	if !allowed {
		by := DeniedByIdentity
		switch {
		case req.RequireResourcePolicy && !resource.allow, crossAccount && identityAllowed:
			by = DeniedByResource
		case identity.allow && p.Boundary != nil && !boundary.allow:
			by = DeniedByBoundary
		case identity.allow && !sessionOK:
			by = DeniedBySession
		}
		return Result{Decision: DecisionImplicitDeny, DeniedBy: by}
	}
	var by []string
	if identityAllowed {
		by = append(by, identity.allowBy...)
	}
	if resourceAllowed {
		by = append(by, resource.allowBy...)
	}
	return Result{Decision: DecisionAllowed, Matched: by}
}

func evalSet(source string, docs []*Document, req Request, kind Kind) statementResult {
	var r statementResult
	for _, d := range docs {
		if d == nil {
			continue
		}
		for i, s := range d.Statement {
			if !statementMatches(s, req, kind) {
				continue
			}
			label := s.Sid
			if label == "" {
				label = fmt.Sprintf("#%d", i+1)
			}
			label = source + ": " + label
			if s.Effect == Deny {
				r.deny = true
				r.denyBy = append(r.denyBy, label)
			} else {
				r.allow = true
				r.allowBy = append(r.allowBy, label)
				if kind == ResourcePolicy && namesCallerDirectly(s, req.Principal) {
					r.direct = true
				}
			}
		}
	}
	return r
}

func statementMatches(s Statement, req Request, kind Kind) bool {
	if kind == ResourcePolicy {
		switch {
		case s.Principal != nil:
			if !principalMatches(s.Principal, req.Principal) {
				return false
			}
		case s.NotPrincipal != nil:
			if principalMatches(s.NotPrincipal, req.Principal) {
				return false
			}
		}
	}

	if len(s.Action) > 0 {
		if !anyAction(s.Action, req.Action) {
			return false
		}
	} else if anyAction(s.NotAction, req.Action) {
		return false
	}

	switch {
	case len(s.Resource) > 0:
		if !anyResource(s.Resource, req.Resource, req.Context) {
			return false
		}
	case len(s.NotResource) > 0:
		if anyResource(s.NotResource, req.Resource, req.Context) {
			return false
		}
	}

	return len(s.Condition) == 0 || evalCondition(s.Condition, req.Context)
}

func anyAction(patterns Values, action string) bool {
	for _, p := range patterns {
		if matchAction(p, action) {
			return true
		}
	}
	return false
}

func anyResource(patterns Values, resource string, ctx Context) bool {
	for _, p := range patterns {
		expanded, ok := substitute(p, ctx)
		if !ok {
			continue
		}
		if MatchARN(expanded, resource) {
			return true
		}
	}
	return false
}

// principalMatches implements the Principal element of resource policies.
func principalMatches(p *Principal, caller Caller) bool {
	if p.Wildcard {
		return true
	}
	for typ, values := range p.Values {
		for _, v := range values {
			switch typ {
			case "AWS":
				if awsPrincipalMatches(v, caller) {
					return true
				}
			case "Service":
				if caller.Service != "" && strings.EqualFold(v, caller.Service) {
					return true
				}
			case "Federated":
				if caller.Federated != "" && (v == "*" || v == caller.Federated) {
					return true
				}
			}
		}
	}
	return false
}

func awsPrincipalMatches(v string, caller Caller) bool {
	switch {
	case v == "*":
		return true
	case caller.Account != "" && (v == caller.Account || v == "arn:aws:iam::"+caller.Account+":root"):
		return true
	case caller.ARN != "" && v == caller.ARN:
		return true
	case caller.RoleARN != "" && v == caller.RoleARN:
		return true
	}
	return false
}

// namesCallerDirectly reports whether an Allow statement of a resource policy
// grants the caller itself rather than its whole account. NotPrincipal
// statements grant everyone else directly.
func namesCallerDirectly(s Statement, caller Caller) bool {
	if s.Principal == nil {
		return true
	}
	if s.Principal.Wildcard {
		return true
	}
	for typ, values := range s.Principal.Values {
		for _, v := range values {
			switch {
			case typ == "Service" && caller.Service != "" && strings.EqualFold(v, caller.Service):
				return true
			case typ == "Federated" && caller.Federated != "" && (v == "*" || v == caller.Federated):
				return true
			case typ != "AWS":
			case v == "*", caller.ARN != "" && v == caller.ARN, caller.RoleARN != "" && v == caller.RoleARN:
				return true
			case caller.IsRoot() && (v == caller.Account || v == "arn:aws:iam::"+caller.Account+":root"):
				return true
			}
		}
	}
	return false
}

// resourceNamesSession reports whether the resource policy grants the session
// ARN itself (such grants are not limited by session policies).
func resourceNamesSession(d *Document, req Request) bool {
	if d == nil || req.Principal.RoleARN == "" {
		return false
	}
	for _, s := range d.Statement {
		if s.Effect != Allow || s.Principal == nil {
			continue
		}
		for _, v := range s.Principal.Values["AWS"] {
			if v == req.Principal.ARN && statementMatches(s, req, ResourcePolicy) {
				return true
			}
		}
	}
	return false
}

// DenyMessage is the AWS-style AccessDenied message for a denied request.
func DenyMessage(principalARN, action, resource, decision string) string {
	return Result{Decision: decision}.DenyMessage(principalARN, action, resource)
}
