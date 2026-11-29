package iam

import (
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
)

// Session is a set of STS temporary credentials (ASIA access key). The
// session token is stored only as a SHA-256 hash.
type Session struct {
	AccessKeyID     string    `json:"AccessKeyId"`
	SecretAccessKey string    `json:"SecretAccessKey"`
	TokenHash       string    `json:"TokenHash"`
	Expiration      time.Time `json:"Expiration"`
	IssuedAt        time.Time `json:"IssuedAt"`
	// Kind is AssumedRole, FederatedUser or User (GetSessionToken).
	Kind string `json:"Kind"`
	// RoleName / SessionName for AssumedRole; UserName for User and the
	// federating user of FederatedUser; FederatedName for FederatedUser.
	RoleName       string            `json:"RoleName,omitempty"`
	SessionName    string            `json:"SessionName,omitempty"`
	UserName       string            `json:"UserName,omitempty"`
	FederatedName  string            `json:"FederatedName,omitempty"`
	SessionPolicy  []string          `json:"SessionPolicy,omitempty"`
	Tags           map[string]string `json:"Tags,omitempty"`
	SourceIdentity string            `json:"SourceIdentity,omitempty"`
}

// Credentials are temporary credentials returned by STS.
type Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	Expiration      time.Time
}

func (e *Engine) newSession(tx kv.Tx, s *Session, duration time.Duration) (*Credentials, error) {
	if err := e.purgeExpiredSessions(tx); err != nil {
		return nil, err
	}
	token := randomToken(96)
	s.AccessKeyID = newUniqueID("ASIA", 16)
	s.SecretAccessKey = newSecret()
	s.TokenHash = HashToken(token)
	s.IssuedAt = e.now()
	s.Expiration = s.IssuedAt.Add(duration)
	if err := kv.PutJSON(tx, bucketSessions, s.AccessKeyID, s); err != nil {
		return nil, err
	}
	return &Credentials{AccessKeyID: s.AccessKeyID, SecretAccessKey: s.SecretAccessKey, SessionToken: token, Expiration: s.Expiration}, nil
}

func (e *Engine) purgeExpiredSessions(tx kv.Tx) error {
	sessions, err := kv.ListJSON[*Session](tx, bucketSessions, "")
	if err != nil {
		return err
	}
	now := e.now()
	for _, s := range sessions {
		if now.After(s.Expiration) {
			if err := tx.Delete(bucketSessions, s.AccessKeyID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) resolveSession(r kv.Reader, s *Session, token string) (*Principal, error) {
	if token == "" || !secretsEqual(HashToken(token), s.TokenHash) {
		return nil, errInvalidClientToken()
	}
	if e.now().After(s.Expiration) {
		return nil, errExpiredToken()
	}
	var id *iampolicy.Identity
	switch s.Kind {
	case iampolicy.TypeAssumedRole:
		role, err := loadRole(r, s.RoleName)
		if err != nil {
			return nil, errInvalidClientToken()
		}
		if id, err = e.roleIdentity(r, role); err != nil {
			return nil, err
		}
		id.ARN = e.assumedRoleARN(role.RoleName, s.SessionName)
		id.UserID = role.RoleID + ":" + s.SessionName
		id.SessionName = s.SessionName
	case iampolicy.TypeFederatedUser:
		u, err := loadUser(r, s.UserName)
		if err != nil {
			return nil, errInvalidClientToken()
		}
		if id, err = e.userIdentity(r, u); err != nil {
			return nil, err
		}
		id.Type = iampolicy.TypeFederatedUser
		id.ARN = e.federatedUserARN(s.FederatedName)
		id.UserID = e.opts.AccountID + ":" + s.FederatedName
		id.UserName = ""
		id.SessionRequired = true
	default: // GetSessionToken: same permissions as the long-term credentials.
		if s.UserName == "" {
			id = e.rootIdentity("")
			break
		}
		u, err := loadUser(r, s.UserName)
		if err != nil {
			return nil, errInvalidClientToken()
		}
		if id, err = e.userIdentity(r, u); err != nil {
			return nil, err
		}
	}
	id.AccessKeyID = s.AccessKeyID
	id.SessionPolicies = s.SessionPolicy
	id.SourceIdentity = s.SourceIdentity
	if len(s.Tags) > 0 {
		if id.Tags == nil {
			id.Tags = map[string]string{}
		}
		for k, v := range s.Tags {
			id.Tags[k] = v
		}
	}
	id.TokenIssueTime = ptrTime(s.IssuedAt)
	id.Expiration = ptrTime(s.Expiration)
	return &Principal{SecretAccessKey: s.SecretAccessKey, Identity: id}, nil
}

func (e *Engine) assumedRoleARN(role, session string) string {
	return "arn:" + e.opts.Partition + ":sts::" + e.opts.AccountID + ":assumed-role/" + role + "/" + session
}

func (e *Engine) federatedUserARN(name string) string {
	return "arn:" + e.opts.Partition + ":sts::" + e.opts.AccountID + ":federated-user/" + name
}

// AssumeRoleInput is the input of AssumeRole.
type AssumeRoleInput struct {
	RoleArn         string
	RoleSessionName string
	DurationSeconds int
	Policy          string
	PolicyArns      []string
	Tags            []Tag
	SourceIdentity  string
	ExternalID      string
}

// AssumedRole is the result of AssumeRole.
type AssumedRole struct {
	Credentials      *Credentials
	AssumedRoleArn   string
	AssumedRoleID    string
	PackedPolicySize int
	SourceIdentity   string
}

// AssumeRole returns temporary credentials for a role. The caller needs an
// sts:AssumeRole Allow from the role trust policy (and, when the trust policy
// trusts the whole account, from its own identity-based policies too).
func (e *Engine) AssumeRole(caller *iampolicy.Identity, in AssumeRoleInput, ctx iampolicy.Context) (*AssumedRole, error) {
	if l := len(in.RoleSessionName); l < 2 || l > 64 || !nameRe.MatchString(in.RoleSessionName) {
		return nil, errValidation("RoleSessionName must be 2-64 characters of [\\w+=,.@-]")
	}
	if in.SourceIdentity != "" && caller.SourceIdentity != "" && in.SourceIdentity != caller.SourceIdentity {
		return nil, ErrAccessDenied("SourceIdentity cannot be changed in a role chain")
	}
	if in.SourceIdentity == "" {
		in.SourceIdentity = caller.SourceIdentity
	}
	name := in.RoleArn[strings.LastIndex(in.RoleArn, "/")+1:]
	var out *AssumedRole
	err := e.store.Update(func(tx kv.Tx) error {
		role, err := loadRole(tx, name)
		if err != nil || role.Arn != in.RoleArn {
			return ErrAccessDenied("%s", DenyMessage(caller.ARN, "sts:AssumeRole", in.RoleArn, iampolicy.DecisionImplicitDeny))
		}
		duration := in.DurationSeconds
		if duration == 0 {
			duration = 3600
		}
		maxDuration := role.MaxSessionDuration
		if caller.Type == iampolicy.TypeAssumedRole {
			maxDuration = 3600 // role chaining is limited to one hour
		}
		if duration < 900 || duration > maxDuration {
			return errValidation("The requested DurationSeconds exceeds the MaxSessionDuration set for this role (900-%d).", maxDuration)
		}

		trust, err := iampolicy.Parse(role.AssumeRolePolicyDocument, iampolicy.ResourcePolicy)
		if err != nil {
			return err
		}
		c := caller.GlobalContext()
		for k, v := range ctx {
			c[k] = v
		}
		if in.ExternalID != "" {
			c.Set("sts:ExternalId", in.ExternalID)
		}
		c.Set("sts:RoleSessionName", in.RoleSessionName)
		if in.SourceIdentity != "" {
			c.Set("sts:SourceIdentity", in.SourceIdentity)
		}
		tags := tagMap(in.Tags)
		iampolicy.RequestTagContext(c, tags)
		pol, err := caller.Compile()
		if err != nil {
			return err
		}
		pol.Resource = trust
		check := func(action string) error {
			res := iampolicy.Evaluate(iampolicy.Request{
				Principal: caller.Caller(), Action: action, Resource: role.Arn, Context: c,
				ResourceAccount: e.opts.AccountID, RequireResourcePolicy: true,
			}, pol)
			if !res.Allowed() {
				return ErrAccessDenied("%s", res.DenyMessage(caller.ARN, action, role.Arn))
			}
			return nil
		}
		if err := check("sts:AssumeRole"); err != nil {
			return err
		}
		if len(tags) > 0 {
			if err := check("sts:TagSession"); err != nil {
				return err
			}
		}
		if in.SourceIdentity != "" && caller.SourceIdentity == "" {
			if err := check("sts:SetSourceIdentity"); err != nil {
				return err
			}
		}

		sessionPolicies, err := e.sessionPolicies(tx, in.Policy, in.PolicyArns)
		if err != nil {
			return err
		}
		// Transitive: tags of the calling role session carry over.
		for k, v := range caller.Tags {
			if caller.Type == iampolicy.TypeAssumedRole {
				if _, set := tags[k]; !set {
					if tags == nil {
						tags = map[string]string{}
					}
					tags[k] = v
				}
			}
		}
		creds, err := e.newSession(tx, &Session{
			Kind: iampolicy.TypeAssumedRole, RoleName: role.RoleName, SessionName: in.RoleSessionName,
			SessionPolicy: sessionPolicies, Tags: tags, SourceIdentity: in.SourceIdentity,
		}, time.Duration(duration)*time.Second)
		if err != nil {
			return err
		}
		now := e.now()
		role.LastUsedDate, role.LastUsedRegion = &now, e.opts.Region
		if err := kv.PutJSON(tx, bucketRoles, key(role.RoleName), role); err != nil {
			return err
		}
		out = &AssumedRole{
			Credentials: creds, AssumedRoleArn: e.assumedRoleARN(role.RoleName, in.RoleSessionName),
			AssumedRoleID: role.RoleID + ":" + in.RoleSessionName, PackedPolicySize: packedSize(sessionPolicies),
			SourceIdentity: in.SourceIdentity,
		}
		return nil
	})
	return out, err
}

func packedSize(policies []string) int {
	n := 0
	for _, p := range policies {
		n += len(p)
	}
	return n * 100 / 2048
}

// sessionPolicies validates an inline session policy and resolves managed
// session policy ARNs into documents.
func (e *Engine) sessionPolicies(r kv.Reader, inline string, arns []string) ([]string, error) {
	var out []string
	if inline != "" {
		if len(inline) > 2048 {
			return nil, newError(400, "PackedPolicyTooLarge", "Session policy is larger than 2048 characters")
		}
		if err := validatePolicy(inline, iampolicy.IdentityPolicy); err != nil {
			return nil, err
		}
		out = append(out, inline)
	}
	if len(arns) > 10 {
		return nil, errValidation("At most 10 managed session policies are allowed")
	}
	for _, arn := range arns {
		p, err := e.loadManagedPolicy(r, arn)
		if err != nil {
			return nil, err
		}
		out = append(out, p.DefaultDocument())
	}
	return out, nil
}

// GetSessionToken returns temporary credentials with the permissions of an
// IAM user (or the root user). Only long-term credentials may call it.
func (e *Engine) GetSessionToken(caller *iampolicy.Identity, durationSeconds int) (*Credentials, error) {
	if caller.TokenIssueTime != nil {
		return nil, ErrAccessDenied("Cannot call GetSessionToken with session credentials")
	}
	if durationSeconds == 0 {
		durationSeconds = 43200
	}
	maxDuration := 129600
	if caller.Type == iampolicy.TypeRoot {
		maxDuration = 3600
	}
	if durationSeconds < 900 || durationSeconds > maxDuration {
		return nil, errValidation("DurationSeconds must be between 900 and %d", maxDuration)
	}
	var creds *Credentials
	err := e.store.Update(func(tx kv.Tx) error {
		var err error
		creds, err = e.newSession(tx, &Session{Kind: iampolicy.TypeUser, UserName: caller.UserName}, time.Duration(durationSeconds)*time.Second)
		return err
	})
	return creds, err
}

// GetFederationToken returns temporary credentials for a federated user:
// the intersection of the calling user's policies and the session policies.
func (e *Engine) GetFederationToken(caller *iampolicy.Identity, name, policy string, policyArns []string, durationSeconds int, tags []Tag) (*Credentials, string, string, error) {
	if caller.Type != iampolicy.TypeUser || caller.TokenIssueTime != nil {
		return nil, "", "", ErrAccessDenied("GetFederationToken must be called with the long-term credentials of an IAM user")
	}
	if l := len(name); l < 2 || l > 32 || !nameRe.MatchString(name) {
		return nil, "", "", errValidation("Name must be 2-32 characters of [\\w+=,.@-]")
	}
	if durationSeconds == 0 {
		durationSeconds = 43200
	}
	if durationSeconds < 900 || durationSeconds > 129600 {
		return nil, "", "", errValidation("DurationSeconds must be between 900 and 129600")
	}
	var creds *Credentials
	err := e.store.Update(func(tx kv.Tx) error {
		sp, err := e.sessionPolicies(tx, policy, policyArns)
		if err != nil {
			return err
		}
		creds, err = e.newSession(tx, &Session{
			Kind: iampolicy.TypeFederatedUser, UserName: caller.UserName, FederatedName: name,
			SessionPolicy: sp, Tags: tagMap(tags),
		}, time.Duration(durationSeconds)*time.Second)
		return err
	})
	if err != nil {
		return nil, "", "", err
	}
	return creds, e.federatedUserARN(name), e.opts.AccountID + ":" + name, nil
}
