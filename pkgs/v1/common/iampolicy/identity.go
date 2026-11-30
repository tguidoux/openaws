package iampolicy

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// Identity types (aws:PrincipalType values).
const (
	TypeRoot          = "Account"
	TypeUser          = "User"
	TypeAssumedRole   = "AssumedRole"
	TypeFederatedUser = "FederatedUser"
)

// Identity is an authenticated principal as resolved by OpenIAM, with the
// policies that apply to it. Services receive it from the OpenIAM
// authentication API (pkgs/v1/server/iamauth) and evaluate requests locally.
type Identity struct {
	// Type is Account (root), User, AssumedRole or FederatedUser.
	Type string `json:"type"`
	// ARN is the caller ARN (GetCallerIdentity Arn).
	ARN string `json:"arn"`
	// Account is the caller's account ID.
	Account string `json:"account"`
	// UserID is the principal ID (GetCallerIdentity UserId): the user ID,
	// "<roleId>:<sessionName>", "<account>:<name>" or the account ID.
	UserID string `json:"userId"`
	// AccessKeyID is the access key used for the request.
	AccessKeyID string `json:"accessKeyId"`
	// UserName is the IAM user name (users and their session tokens).
	UserName string `json:"userName,omitempty"`
	// RoleARN, RoleName and SessionName describe an assumed-role session.
	RoleARN     string `json:"roleArn,omitempty"`
	RoleName    string `json:"roleName,omitempty"`
	SessionName string `json:"sessionName,omitempty"`
	// SourceIdentity is the sts:SourceIdentity of a role session.
	SourceIdentity string `json:"sourceIdentity,omitempty"`
	// Policies are the identity-based policy documents (JSON).
	Policies []string `json:"policies,omitempty"`
	// Boundary is the permissions boundary document (JSON), if any.
	Boundary string `json:"boundary,omitempty"`
	// SessionPolicies are the session policy documents (JSON), if any.
	SessionPolicies []string `json:"sessionPolicies,omitempty"`
	// SessionRequired denies everything not allowed by a session policy
	// (federated users).
	SessionRequired bool `json:"sessionRequired,omitempty"`
	// Tags are the principal tags (aws:PrincipalTag/<key>), session tags
	// taking precedence over the user or role tags.
	Tags map[string]string `json:"tags,omitempty"`
	// TokenIssueTime is set for temporary credentials.
	TokenIssueTime *time.Time `json:"tokenIssueTime,omitempty"`
	// Expiration is set for temporary credentials.
	Expiration *time.Time `json:"expiration,omitempty"`

	compileMu sync.Mutex
	compiled  *Policies
}

// Caller returns the principal used by Evaluate.
func (id *Identity) Caller() Caller {
	return Caller{ARN: id.ARN, Account: id.Account, RoleARN: id.RoleARN}
}

// DisplayName is a short, human-readable name of the principal.
func (id *Identity) DisplayName() string {
	switch {
	case id.UserName != "":
		return id.UserName
	case id.SessionName != "":
		return id.RoleName + "/" + id.SessionName
	case id.Type == TypeRoot:
		return "root"
	default:
		return id.AccessKeyID
	}
}

// Compile parses the policy documents of the identity. The result is cached
// on the identity (identities are immutable once resolved).
func (id *Identity) Compile() (Policies, error) {
	id.compileMu.Lock()
	defer id.compileMu.Unlock()
	if id.compiled != nil {
		return *id.compiled, nil
	}
	p, err := id.compile()
	if err != nil {
		return p, err
	}
	id.compiled = &p
	return p, nil
}

func (id *Identity) compile() (Policies, error) {
	var p Policies
	for _, doc := range id.Policies {
		d, err := Parse(doc, IdentityPolicy)
		if err != nil {
			return p, fmt.Errorf("identity policy: %w", err)
		}
		p.Identity = append(p.Identity, d)
	}
	if id.Boundary != "" {
		d, err := Parse(id.Boundary, IdentityPolicy)
		if err != nil {
			return p, fmt.Errorf("permissions boundary: %w", err)
		}
		p.Boundary = d
	}
	for _, doc := range id.SessionPolicies {
		d, err := Parse(doc, IdentityPolicy)
		if err != nil {
			return p, fmt.Errorf("session policy: %w", err)
		}
		p.Session = append(p.Session, d)
	}
	p.SessionRequired = id.SessionRequired
	return p, nil
}

// GlobalContext returns the global condition keys describing the principal
// (aws:PrincipalArn, aws:username, aws:PrincipalTag/..., ...). Request keys
// (aws:SourceIp, aws:CurrentTime, ...) are added by the caller.
func (id *Identity) GlobalContext() Context {
	c := Context{}
	c.Set("aws:PrincipalArn", id.principalARN())
	c.Set("aws:PrincipalAccount", id.Account)
	c.Set("aws:PrincipalType", id.Type)
	c.Set("aws:userid", id.UserID)
	if id.UserName != "" {
		c.Set("aws:username", id.UserName)
	}
	if id.SourceIdentity != "" {
		c.Set("aws:SourceIdentity", id.SourceIdentity)
	}
	c.Set("aws:MultiFactorAuthPresent", "false")
	if id.TokenIssueTime != nil {
		c.Set("aws:TokenIssueTime", id.TokenIssueTime.UTC().Format(time.RFC3339))
	}
	keys := make([]string, 0, len(id.Tags))
	for k, v := range id.Tags {
		c.Set("aws:PrincipalTag/"+k, v)
		keys = append(keys, k)
	}
	if len(keys) > 0 {
		c.SetMulti("aws:PrincipalTagKeys", keys)
	}
	return c
}

// principalARN is the aws:PrincipalArn value: the role ARN for role
// sessions, the caller ARN otherwise.
func (id *Identity) principalARN() string {
	if id.RoleARN != "" {
		return id.RoleARN
	}
	return id.ARN
}

// ResourceContext adds the aws:ResourceTag/<key> condition keys.
func ResourceContext(c Context, tags map[string]string) {
	for k, v := range tags {
		c.Set("aws:ResourceTag/"+k, v)
	}
}

// RequestTagContext adds aws:RequestTag/<key> and aws:TagKeys.
func RequestTagContext(c Context, tags map[string]string) {
	keys := make([]string, 0, len(tags))
	for k, v := range tags {
		c.Set("aws:RequestTag/"+k, v)
		keys = append(keys, k)
	}
	if len(keys) > 0 {
		c.SetMulti("aws:TagKeys", keys)
	}
}

// AccountOfARN returns the account component of an ARN ("" when absent).
func AccountOfARN(arn string) string {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) != 6 {
		return ""
	}
	return parts[4]
}
