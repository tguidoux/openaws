package iam

import (
	"net/http"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// Authentication errors (AWS error codes).
func errInvalidClientToken() *Error {
	return newError(http.StatusForbidden, "InvalidClientTokenId", "The security token included in the request is invalid.")
}

func errExpiredToken() *Error {
	return newError(http.StatusForbidden, "ExpiredToken", "The security token included in the request is expired")
}

func errSignature() *Error {
	return newError(http.StatusForbidden, "SignatureDoesNotMatch", "The request signature we calculated does not match the signature you provided.")
}

// Principal is a resolved access key: the secret needed to verify request
// signatures and the identity it belongs to.
type Principal struct {
	SecretAccessKey string
	Identity        *iampolicy.Identity
	// userKey is set for the long-term access key of an IAM user (to record
	// its last use).
	userKey *AccessKey
}

// Resolve looks up an access key and returns its secret and identity:
//   - root access keys (the credential store: keys created in the UI, the
//     admin API or the console onboarding) belong to the account root user;
//   - AKIA keys of IAM users carry the user's policies, its groups' policies
//     and its permissions boundary;
//   - ASIA keys are STS temporary credentials and require their session
//     token (sessionToken).
func (e *Engine) Resolve(accessKeyID, sessionToken string) (*Principal, error) {
	if accessKeyID == "" {
		return nil, errInvalidClientToken()
	}
	var p *Principal
	err := e.store.View(func(r kv.Reader) error {
		if s, err := getJSON[Session](r, bucketSessions, accessKeyID); err == nil {
			var err error
			p, err = e.resolveSession(r, s, sessionToken)
			return err
		} else if !isNotFound(err) {
			return err
		}
		if k, err := getJSON[AccessKey](r, bucketKeys, accessKeyID); err == nil {
			if k.Status != StatusActive {
				return errInvalidClientToken()
			}
			u, err := loadUser(r, k.UserName)
			if err != nil {
				return errInvalidClientToken()
			}
			id, err := e.userIdentity(r, u)
			if err != nil {
				return err
			}
			id.AccessKeyID = accessKeyID
			p = &Principal{SecretAccessKey: k.SecretAccessKey, Identity: id, userKey: k}
			return nil
		} else if !isNotFound(err) {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if p != nil {
		return p, nil
	}
	if e.opts.RootCredentials != nil {
		if cred, err := e.opts.RootCredentials.GetByAccessKeyID(accessKeyID); err == nil && cred != nil {
			return &Principal{SecretAccessKey: cred.SecretAccessKey, Identity: e.rootIdentity(accessKeyID)}, nil
		}
	}
	return nil, errInvalidClientToken()
}

// RecordUse records the last use of a user access key (GetAccessKeyLastUsed).
func (e *Engine) RecordUse(p *Principal, service, region string) {
	if p != nil && p.userKey != nil {
		e.recordKeyUse(p.userKey, service, region)
	}
}

// AuthenticateSecret resolves an access key and checks its secret (the
// legacy Query protocol AWSAccessKeyId / AWSSecretAccessKey parameters and
// API-key intakes).
func (e *Engine) AuthenticateSecret(accessKeyID, secret, sessionToken string) (*iampolicy.Identity, error) {
	p, err := e.Resolve(accessKeyID, sessionToken)
	if err != nil {
		return nil, err
	}
	if !secretsEqual(p.SecretAccessKey, secret) {
		return nil, errSignature()
	}
	return p.Identity, nil
}

// SigningKey resolves an access key and derives its SigV4 signing key for
// one credential scope, so the secret never leaves OpenIAM.
func (e *Engine) SigningKey(accessKeyID, sessionToken, date, region, service string) ([]byte, *iampolicy.Identity, error) {
	p, err := e.Resolve(accessKeyID, sessionToken)
	if err != nil {
		return nil, nil, err
	}
	e.RecordUse(p, service, region)
	return credentials.DeriveSigningKey(p.SecretAccessKey, date, region, service), p.Identity, nil
}

func (e *Engine) rootIdentity(accessKeyID string) *iampolicy.Identity {
	return &iampolicy.Identity{
		Type: iampolicy.TypeRoot, ARN: e.RootARN(), Account: e.opts.AccountID,
		UserID: e.opts.AccountID, AccessKeyID: accessKeyID,
	}
}

func tagMap(tags []Tag) map[string]string {
	if len(tags) == 0 {
		return nil
	}
	m := make(map[string]string, len(tags))
	for _, t := range tags {
		m[t.Key] = t.Value
	}
	return m
}

// holderDocuments returns the inline and attached policy documents of h.
func (e *Engine) holderDocuments(r kv.Reader, h *PolicyHolder) ([]string, error) {
	var docs []string
	for _, name := range sortedKeys(h.InlinePolicies) {
		docs = append(docs, h.InlinePolicies[name])
	}
	for _, arn := range h.AttachedPolicies {
		p, err := e.loadManagedPolicy(r, arn)
		if err != nil {
			continue
		}
		docs = append(docs, p.DefaultDocument())
	}
	return docs, nil
}

func (e *Engine) boundaryDocument(r kv.Reader, arn string) string {
	if arn == "" {
		return ""
	}
	p, err := e.loadManagedPolicy(r, arn)
	if err != nil {
		// A deleted boundary would otherwise lift the restriction: deny all.
		return `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"*","Resource":"*"}]}`
	}
	return p.DefaultDocument()
}

func (e *Engine) userIdentity(r kv.Reader, u *User) (*iampolicy.Identity, error) {
	docs, err := e.holderDocuments(r, &u.PolicyHolder)
	if err != nil {
		return nil, err
	}
	for _, name := range u.Groups {
		g, err := loadGroup(r, name)
		if err != nil {
			continue
		}
		gd, err := e.holderDocuments(r, &g.PolicyHolder)
		if err != nil {
			return nil, err
		}
		docs = append(docs, gd...)
	}
	return &iampolicy.Identity{
		Type: iampolicy.TypeUser, ARN: u.Arn, Account: e.opts.AccountID, UserID: u.UserID,
		UserName: u.UserName, Policies: docs, Boundary: e.boundaryDocument(r, u.PermissionsBoundary),
		Tags: tagMap(u.Tags),
	}, nil
}

func (e *Engine) roleIdentity(r kv.Reader, role *Role) (*iampolicy.Identity, error) {
	docs, err := e.holderDocuments(r, &role.PolicyHolder)
	if err != nil {
		return nil, err
	}
	return &iampolicy.Identity{
		Type: iampolicy.TypeAssumedRole, Account: e.opts.AccountID, RoleARN: role.Arn, RoleName: role.RoleName,
		Policies: docs, Boundary: e.boundaryDocument(r, role.PermissionsBoundary), Tags: tagMap(role.Tags),
	}, nil
}

// PrincipalIdentity returns the identity of a user ("user") or role
// ("role") for the policy simulator.
func (e *Engine) PrincipalIdentity(arn string) (*iampolicy.Identity, error) {
	var id *iampolicy.Identity
	err := e.store.View(func(r kv.Reader) error {
		parts := strings.SplitN(arn, ":", 6)
		if len(parts) != 6 || parts[2] != "iam" {
			return errInvalidInput("Invalid principal ARN %s", arn)
		}
		resource := parts[5]
		name := resource[strings.LastIndex(resource, "/")+1:]
		switch {
		case strings.HasPrefix(resource, "user/"):
			u, err := loadUser(r, name)
			if err != nil {
				return err
			}
			id, err = e.userIdentity(r, u)
			return err
		case strings.HasPrefix(resource, "role/"):
			role, err := loadRole(r, name)
			if err != nil {
				return err
			}
			if id, err = e.roleIdentity(r, role); err != nil {
				return err
			}
			id.ARN = role.Arn
			return nil
		case strings.HasPrefix(resource, "group/"):
			g, err := loadGroup(r, name)
			if err != nil {
				return err
			}
			docs, err := e.holderDocuments(r, &g.PolicyHolder)
			id = &iampolicy.Identity{Type: iampolicy.TypeUser, ARN: g.Arn, Account: e.opts.AccountID, Policies: docs}
			return err
		case resource == "root":
			id = e.rootIdentity("")
			return nil
		}
		return errInvalidInput("Invalid principal ARN %s", arn)
	})
	return id, err
}

// Authorize evaluates an action of the IAM / STS API for a caller.
func (e *Engine) Authorize(id *iampolicy.Identity, action, resource string, ctx iampolicy.Context) error {
	pol, err := id.Compile()
	if err != nil {
		return err
	}
	c := id.GlobalContext()
	for k, v := range ctx {
		c[k] = v
	}
	res := iampolicy.Evaluate(iampolicy.Request{
		Principal: id.Caller(), Action: action, Resource: resource, Context: c,
		ResourceAccount: e.opts.AccountID,
	}, pol)
	if res.Allowed() {
		return nil
	}
	return ErrAccessDenied("%s", res.DenyMessage(id.ARN, action, resource))
}

// DenyMessage is the AWS-style AccessDenied message.
func DenyMessage(principalARN, action, resource, decision string) string {
	return iampolicy.DenyMessage(principalARN, action, resource, decision)
}

func ptrTime(t time.Time) *time.Time { return &t }
