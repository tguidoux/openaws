package iamauth

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

// Resource is one resource a request acts on.
type Resource struct {
	// ARN is the resource ARN ("*" for actions without resource-level
	// permissions).
	ARN string
	// Policy is the resource-based policy document (JSON), if any.
	Policy string
	// Tags are the resource tags (aws:ResourceTag/<key>).
	Tags map[string]string
	// Action, when set, overrides the request action for this resource
	// (without the service prefix), e.g. the s3:GetObject check on the source
	// of a copy whose destination is checked as s3:PutObject.
	Action string
}

// Target is the IAM view of one API request.
type Target struct {
	// Action is the action name without the service prefix ("SendMessage").
	Action string
	// Resources are the resources the request acts on. Every one must be
	// allowed. Empty means "*".
	Resources []Resource
	// Context holds service-specific condition keys (sqs:..., aws:RequestTag/...).
	Context iampolicy.Context
}

// Mapper describes a request. It returns a nil Target for requests that are
// not API calls (the service then answers them, typically with an unknown
// operation error).
type Mapper func(r *http.Request, body []byte) (*Target, error)

// Authorizer evaluates requests against the caller's IAM policies.
type Authorizer struct {
	// Service is the IAM service prefix of actions ("sqs", "ssm", ...).
	Service string
	// Account owns the service's resources.
	Account string
	// Map describes each request.
	Map Mapper
	// Now overrides the clock (tests).
	Now func() time.Time
}

// Authorize implements middleware.AuthOptions.Authorize. Requests
// authenticated without OpenIAM (id == nil) are allowed, as before OpenIAM.
func (a *Authorizer) Authorize(r *http.Request, body []byte, id *iampolicy.Identity) error {
	if id == nil {
		return nil
	}
	t, err := a.Map(r, body)
	if err != nil {
		return err
	}
	if t == nil || t.Action == "" {
		return nil
	}
	return a.Check(r, id, t.Action, t.Resources, t.Context)
}

// Check evaluates one action (without the service prefix) on resources for
// an identity, with the request's global condition keys and extra. A
// resource with its own Action is evaluated for that action instead.
func (a *Authorizer) Check(r *http.Request, id *iampolicy.Identity, action string, resources []Resource, extra iampolicy.Context) error {
	pol, err := id.Compile()
	if err != nil {
		return &middleware.AuthError{Code: "AccessDenied", Message: "invalid policy attached to the caller: " + err.Error()}
	}
	base := id.GlobalContext()
	if r != nil {
		for k, v := range RequestContext(r, a.now()) {
			base[k] = v
		}
	} else {
		base.Set("aws:CurrentTime", a.now().UTC().Format(time.RFC3339))
	}
	base.Set("aws:ResourceAccount", a.Account)
	for k, v := range extra {
		base[k] = v
	}
	if len(resources) == 0 {
		resources = []Resource{{ARN: "*"}}
	}
	for _, res := range resources {
		resAction := action
		if res.Action != "" {
			resAction = res.Action
		}
		resAction = a.Service + ":" + resAction
		ctx := base
		if len(res.Tags) > 0 {
			ctx = iampolicy.Context{}
			for k, v := range base {
				ctx[k] = v
			}
			iampolicy.ResourceContext(ctx, res.Tags)
		}
		p := pol
		p.Resource = nil
		if res.Policy != "" {
			// An invalid stored resource policy grants nothing.
			if d, err := iampolicy.Parse(res.Policy, iampolicy.ResourcePolicy); err == nil {
				p.Resource = d
			}
		}
		account := iampolicy.AccountOfARN(res.ARN)
		if account == "" {
			account = a.Account
		}
		result := iampolicy.Evaluate(iampolicy.Request{
			Principal: id.Caller(), Action: resAction, Resource: res.ARN,
			ResourceAccount: account, Context: ctx,
		}, p)
		if !result.Allowed() {
			return &middleware.AuthError{Code: "AccessDenied", Message: result.DenyMessage(id.ARN, resAction, res.ARN)}
		}
	}
	return nil
}

// AnonymousPrincipal is the principal name of unsigned requests in
// AccessDenied messages.
const AnonymousPrincipal = "anonymous"

// CheckAnonymous evaluates one action (without the service prefix) on
// resources for an unsigned request, like AWS evaluates anonymous callers:
// only resource-based policy statements whose Principal is "*" (or
// {"AWS": "*"}) can allow it, identity-based policies never apply, an
// explicit Deny wins and a resource without a policy denies. A resource
// with its own Action is evaluated for that action instead.
func (a *Authorizer) CheckAnonymous(r *http.Request, action string, resources []Resource, extra iampolicy.Context) error {
	base := iampolicy.Context{}
	if r != nil {
		base = RequestContext(r, a.now())
	} else {
		base.Set("aws:CurrentTime", a.now().UTC().Format(time.RFC3339))
	}
	base.Set("aws:PrincipalType", "Anonymous")
	base.Set("aws:ResourceAccount", a.Account)
	for k, v := range extra {
		base[k] = v
	}
	if len(resources) == 0 {
		resources = []Resource{{ARN: "*"}}
	}
	for _, res := range resources {
		resAction := action
		if res.Action != "" {
			resAction = res.Action
		}
		resAction = a.Service + ":" + resAction
		deny := &middleware.AuthError{Code: "AccessDenied", Message: iampolicy.DenyMessage(AnonymousPrincipal, resAction, res.ARN, iampolicy.DecisionImplicitDeny)}
		if res.Policy == "" {
			return deny
		}
		// An invalid stored resource policy grants nothing.
		doc, err := iampolicy.Parse(res.Policy, iampolicy.ResourcePolicy)
		if err != nil {
			return deny
		}
		ctx := base
		if len(res.Tags) > 0 {
			ctx = iampolicy.Context{}
			for k, v := range base {
				ctx[k] = v
			}
			iampolicy.ResourceContext(ctx, res.Tags)
		}
		account := iampolicy.AccountOfARN(res.ARN)
		if account == "" {
			account = a.Account
		}
		// The anonymous caller has no ARN or account: only "*" principals match.
		result := iampolicy.Evaluate(iampolicy.Request{
			Action: resAction, Resource: res.ARN, ResourceAccount: account, Context: ctx,
		}, iampolicy.Policies{Resource: doc})
		if !result.Allowed() {
			return &middleware.AuthError{Code: "AccessDenied", Message: result.DenyMessage(AnonymousPrincipal, resAction, res.ARN)}
		}
	}
	return nil
}

func (a *Authorizer) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// RequestContext returns the global condition keys of an HTTP request:
// aws:SourceIp, aws:CurrentTime, aws:EpochTime, aws:SecureTransport,
// aws:UserAgent and aws:RequestedRegion.
func RequestContext(r *http.Request, now time.Time) iampolicy.Context {
	c := iampolicy.Context{}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		c.Set("aws:SourceIp", host)
	} else if r.RemoteAddr != "" {
		c.Set("aws:SourceIp", r.RemoteAddr)
	}
	c.Set("aws:CurrentTime", now.UTC().Format(time.RFC3339))
	c.Set("aws:EpochTime", strconv.FormatInt(now.Unix(), 10))
	c.Set("aws:SecureTransport", strconv.FormatBool(r.TLS != nil))
	if ua := r.UserAgent(); ua != "" {
		c.Set("aws:UserAgent", ua)
	}
	if region := signedRegion(r); region != "" {
		c.Set("aws:RequestedRegion", region)
	}
	return c
}

// signedRegion extracts the region of the SigV4 credential scope.
func signedRegion(r *http.Request) string {
	h := r.Header.Get("Authorization")
	i := strings.Index(h, "Credential=")
	if i < 0 {
		return ""
	}
	scope := h[i+len("Credential="):]
	if j := strings.IndexAny(scope, ", "); j >= 0 {
		scope = scope[:j]
	}
	parts := strings.Split(scope, "/")
	if len(parts) != 5 {
		return ""
	}
	return parts[2]
}

// Options are what a service passes to Setup.
type Options struct {
	// Integration is the shared openaws config section (token + iam).
	Token  string
	Config Config
	// Service is the IAM service prefix of actions ("sqs").
	Service string
	// Account owns the service's resources.
	Account string
	// Map describes each request.
	Map Mapper
}

// Enforcement is what a service plugs into middleware.AuthOptions.
type Enforcement struct {
	// Resolver authenticates access keys with OpenIAM.
	Resolver middleware.KeyResolver
	// Authorize evaluates each request against the caller's policies.
	Authorize func(r *http.Request, body []byte, id *iampolicy.Identity) error

	authorizer *Authorizer
}

// CheckKey authenticates an access key and its secret with OpenIAM and
// authorizes one action on resource for it, for endpoints authenticated by
// API keys instead of SigV4 (metric intakes). sessionToken is the session
// token of temporary credentials ("" for long-term keys; see
// SessionTokenHeader). r may be nil (gRPC). It returns the caller identity.
func (e *Enforcement) CheckKey(ctx context.Context, r *http.Request, accessKeyID, secret, sessionToken, action, resource string, extra iampolicy.Context) (*iampolicy.Identity, error) {
	id, err := e.Resolver.AuthenticateSecret(ctx, accessKeyID, secret, sessionToken)
	if err != nil {
		return nil, err
	}
	return id, e.authorizer.Check(r, id, action, []Resource{{ARN: resource}}, extra)
}

// ResolveIdentity returns the current identity of an access key (with the
// session token of temporary credentials) without a request signature, for
// endpoints authenticated by a service-issued token bound to an access key
// (the ECR registry token). It asks OpenIAM for the signing key of the key
// in the service's credential scope and discards the key, so deleted or
// deactivated keys, expired sessions and policy changes are honoured (after
// the client cache delay).
func (e *Enforcement) ResolveIdentity(ctx context.Context, accessKeyID, sessionToken, region, signingService string) (*iampolicy.Identity, error) {
	date := e.authorizer.now().UTC().Format("20060102")
	_, id, err := e.Resolver.SigningKey(ctx, accessKeyID, sessionToken, date, region, signingService)
	if err != nil {
		return nil, err
	}
	return id, nil
}

// CheckIdentity authorizes one action (without the service prefix) on
// resources for an identity resolved by ResolveIdentity. r may be nil.
func (e *Enforcement) CheckIdentity(r *http.Request, id *iampolicy.Identity, action string, resources []Resource, extra iampolicy.Context) error {
	return e.authorizer.Check(r, id, action, resources, extra)
}

// Enabled reports whether OpenIAM enforcement is configured.
func (e *Enforcement) Enabled() bool { return e != nil && e.Resolver != nil }

// Apply sets the OpenIAM options on opts (no-op when not enabled): access
// keys are resolved by OpenIAM instead of the local credential store and
// every request is authorized.
func (e *Enforcement) Apply(opts *middleware.AuthOptions) {
	if !e.Enabled() {
		return
	}
	opts.IAM = e.Resolver
	opts.Authorize = e.Authorize
}

// Setup returns the OpenIAM enforcement of a service, or nil when
// openaws.iam.url is not configured.
func Setup(o Options) *Enforcement {
	if !o.Config.Enabled() {
		return nil
	}
	a := &Authorizer{Service: o.Service, Account: o.Account, Map: o.Map}
	return &Enforcement{Resolver: NewClient(o.Config, o.Token), Authorize: a.Authorize, authorizer: a}
}
