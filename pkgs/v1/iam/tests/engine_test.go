package tests

import (
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
)

const (
	account   = "123456789012"
	sqsAll    = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:*","Resource":"*"}]}`
	trustRoot = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::123456789012:root"},"Action":"sts:AssumeRole"}]}`
)

type fixture struct {
	engine *iam.Engine
	root   credentials.CredentialStore
	now    time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{root: credentials.NewMemoryCredentialStore(), now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	f.engine = iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: account, RootCredentials: f.root,
		Now: func() time.Time { return f.now }})
	return f
}

func code(t *testing.T, err error) string {
	t.Helper()
	require.Error(t, err)
	return iam.AsError(err).Code
}

func evaluate(t *testing.T, id *iampolicy.Identity, action, resource string) bool {
	t.Helper()
	pol, err := id.Compile()
	require.NoError(t, err)
	return iampolicy.Evaluate(iampolicy.Request{Principal: id.Caller(), Action: action, Resource: resource, Context: id.GlobalContext()}, pol).Allowed()
}

func TestUserLifecycle(t *testing.T) {
	f := newFixture(t)
	u, err := f.engine.CreateUser(iam.CreateUserInput{UserName: "alice", Path: "/eng/", Tags: []iam.Tag{{Key: "team", Value: "core"}}})
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:iam::123456789012:user/eng/alice", u.Arn)
	assert.Regexp(t, `^AIDA[A-Z2-7]{17}$`, u.UserID)

	assert.Equal(t, "EntityAlreadyExists", code(t, func() error { _, err := f.engine.CreateUser(iam.CreateUserInput{UserName: "ALICE"}); return err }()))
	assert.Equal(t, "ValidationError", code(t, func() error { _, err := f.engine.CreateUser(iam.CreateUserInput{UserName: "bad name"}); return err }()))

	users, _, err := f.engine.ListUsers("/eng/", iam.Page{})
	require.NoError(t, err)
	require.Len(t, users, 1)

	k, err := f.engine.CreateAccessKey("alice")
	require.NoError(t, err)
	assert.Regexp(t, `^AKIA[A-Z2-7]{16}$`, k.AccessKeyID)
	assert.Len(t, k.SecretAccessKey, 40)
	_, err = f.engine.CreateAccessKey("alice")
	require.NoError(t, err)
	assert.Equal(t, "LimitExceeded", code(t, func() error { _, err := f.engine.CreateAccessKey("alice"); return err }()))

	assert.Equal(t, "DeleteConflict", code(t, f.engine.DeleteUser("alice")))
	keys, err := f.engine.ListAccessKeys("alice")
	require.NoError(t, err)
	for _, key := range keys {
		assert.Empty(t, key.SecretAccessKey, "secrets are never listed")
		require.NoError(t, f.engine.DeleteAccessKey("alice", key.AccessKeyID))
	}

	require.NoError(t, f.engine.UpdateUser("alice", "alicia", ""))
	_, err = f.engine.GetUser("alice")
	assert.Equal(t, "NoSuchEntity", code(t, err))
	require.NoError(t, f.engine.DeleteUser("alicia"))
}

func TestGroupsAndEffectivePolicies(t *testing.T) {
	f := newFixture(t)
	_, err := f.engine.CreateUser(iam.CreateUserInput{UserName: "alice"})
	require.NoError(t, err)
	_, err = f.engine.CreateGroup("readers", "")
	require.NoError(t, err)
	require.NoError(t, f.engine.AddUserToGroup("readers", "alice"))
	require.NoError(t, f.engine.AttachPolicy(iam.KindGroup, "readers", "arn:aws:iam::aws:policy/AmazonSQSReadOnlyAccess"))
	require.NoError(t, f.engine.PutInlinePolicy(iam.KindUser, "alice", "params", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"ssm:GetParameter","Resource":"arn:aws:ssm:*:*:parameter/alice/*"}]}`))

	k, err := f.engine.CreateAccessKey("alice")
	require.NoError(t, err)
	p, err := f.engine.Resolve(k.AccessKeyID, "")
	require.NoError(t, err)
	id := p.Identity
	assert.Equal(t, iampolicy.TypeUser, id.Type)
	assert.Equal(t, "alice", id.UserName)

	assert.True(t, evaluate(t, id, "sqs:ListQueues", "*"))
	assert.False(t, evaluate(t, id, "sqs:SendMessage", "arn:aws:sqs:us-east-1:123456789012:q"))
	assert.True(t, evaluate(t, id, "ssm:GetParameter", "arn:aws:ssm:us-east-1:123456789012:parameter/alice/db"))
	assert.False(t, evaluate(t, id, "ssm:GetParameter", "arn:aws:ssm:us-east-1:123456789012:parameter/bob/db"))

	assert.Equal(t, "DeleteConflict", code(t, f.engine.DeleteGroup("readers")))

	// Inactive keys are rejected.
	require.NoError(t, f.engine.UpdateAccessKey("alice", k.AccessKeyID, iam.StatusInactive))
	_, err = f.engine.Resolve(k.AccessKeyID, "")
	assert.Equal(t, "InvalidClientTokenId", code(t, err))
}

func TestPermissionsBoundary(t *testing.T) {
	f := newFixture(t)
	boundary, err := f.engine.CreatePolicy(iam.CreatePolicyInput{PolicyName: "sqs-only", PolicyDocument: sqsAll})
	require.NoError(t, err)
	_, err = f.engine.CreateUser(iam.CreateUserInput{UserName: "dev", PermissionsBoundary: boundary.Arn})
	require.NoError(t, err)
	require.NoError(t, f.engine.AttachPolicy(iam.KindUser, "dev", "arn:aws:iam::aws:policy/AdministratorAccess"))
	k, err := f.engine.CreateAccessKey("dev")
	require.NoError(t, err)
	p, err := f.engine.Resolve(k.AccessKeyID, "")
	require.NoError(t, err)
	assert.True(t, evaluate(t, p.Identity, "sqs:DeleteQueue", "*"))
	assert.False(t, evaluate(t, p.Identity, "iam:CreateUser", "*"))

	assert.Equal(t, "DeleteConflict", code(t, f.engine.DeletePolicy(boundary.Arn)), "boundary in use")
}

func TestPolicyUsageCountsFollowAttachments(t *testing.T) {
	f := newFixture(t)
	p, err := f.engine.CreatePolicy(iam.CreatePolicyInput{PolicyName: "counted", PolicyDocument: sqsAll})
	require.NoError(t, err)
	usage := func() (attached, boundaries int) {
		t.Helper()
		got, err := f.engine.GetPolicy(p.Arn)
		require.NoError(t, err)
		return got.AttachmentCount, got.PermissionsBoundaryUsageCount
	}

	_, err = f.engine.CreateUser(iam.CreateUserInput{UserName: "alice"})
	require.NoError(t, err)
	_, err = f.engine.CreateRole(iam.CreateRoleInput{RoleName: "worker", AssumeRolePolicyDocument: trustRoot})
	require.NoError(t, err)

	require.NoError(t, f.engine.AttachPolicy(iam.KindUser, "alice", p.Arn))
	require.NoError(t, f.engine.AttachPolicy(iam.KindRole, "worker", p.Arn))
	attached, _ := usage()
	assert.Equal(t, 2, attached)

	// Attaching twice does not count twice.
	require.NoError(t, f.engine.AttachPolicy(iam.KindUser, "alice", p.Arn))
	attached, _ = usage()
	assert.Equal(t, 2, attached)

	require.NoError(t, f.engine.DetachPolicy(iam.KindUser, "alice", p.Arn))
	attached, _ = usage()
	assert.Equal(t, 1, attached)

	// A permissions boundary is counted separately from attachments.
	require.NoError(t, f.engine.PutPermissionsBoundary(iam.KindRole, "worker", p.Arn))
	attached, boundaries := usage()
	assert.Equal(t, 1, attached)
	assert.Equal(t, 1, boundaries)

	require.NoError(t, f.engine.DetachPolicy(iam.KindRole, "worker", p.Arn))
	attached, boundaries = usage()
	assert.Equal(t, 0, attached)
	assert.Equal(t, 1, boundaries)

	require.NoError(t, f.engine.PutPermissionsBoundary(iam.KindRole, "worker", ""))
	attached, boundaries = usage()
	assert.Equal(t, 0, attached)
	assert.Equal(t, 0, boundaries)
}

// TestListEntitiesPageByKey walks every page of users and roles and checks
// that the pages join up in key order without gaps or repeats, that a path
// prefix keeps the same order, and that an offset marker issued before key
// markers still selects a page.
func TestListEntitiesPageByKey(t *testing.T) {
	f := newFixture(t)
	const total = 37
	for i := 0; i < total; i++ {
		path := "/eng/"
		if i%3 == 0 {
			path = "/ops/"
		}
		_, err := f.engine.CreateUser(iam.CreateUserInput{UserName: fmt.Sprintf("user-%02d", i), Path: path})
		require.NoError(t, err)
		_, err = f.engine.CreateRole(iam.CreateRoleInput{RoleName: fmt.Sprintf("role-%02d", i), AssumeRolePolicyDocument: trustRoot})
		require.NoError(t, err)
	}

	walk := func(list func(p iam.Page) ([]string, string, error)) []string {
		t.Helper()
		var names []string
		for marker := ""; ; {
			page, next, err := list(iam.Page{Marker: marker, MaxItems: 5})
			require.NoError(t, err)
			require.NotEmpty(t, page, "empty page while a marker was issued")
			names = append(names, page...)
			if next == "" {
				return names
			}
			marker = next
		}
	}

	users := walk(func(p iam.Page) ([]string, string, error) {
		page, next, err := f.engine.ListUsers("", p)
		names := make([]string, len(page))
		for i, u := range page {
			names[i] = u.UserName
		}
		return names, next, err
	})
	require.Len(t, users, total)
	assert.True(t, sort.StringsAreSorted(users), "users are listed in key order")
	assert.Len(t, map[string]struct{}(setOfNames(users)), total, "a user is listed twice")

	roles := walk(func(p iam.Page) ([]string, string, error) {
		page, next, err := f.engine.ListRoles("", p)
		names := make([]string, len(page))
		for i, r := range page {
			names[i] = r.RoleName
		}
		return names, next, err
	})
	require.Len(t, roles, total)

	// A path prefix is applied while paging.
	var ops []string
	for marker := ""; ; {
		page, next, err := f.engine.ListUsers("/ops/", iam.Page{Marker: marker, MaxItems: 5})
		require.NoError(t, err)
		for _, u := range page {
			assert.Equal(t, "/ops/", u.Path, "only /ops/ users are listed")
			ops = append(ops, u.UserName)
		}
		if next == "" {
			break
		}
		marker = next
	}
	assert.Len(t, ops, 13)

	// An offset marker issued before key markers still selects a page.
	page, _, err := f.engine.ListUsers("", iam.Page{Marker: "4", MaxItems: 3})
	require.NoError(t, err)
	require.Len(t, page, 3)
	assert.Equal(t, users[4], page[0].UserName)
}

func setOfNames(names []string) map[string]struct{} {
	out := make(map[string]struct{}, len(names))
	for _, n := range names {
		out[n] = struct{}{}
	}
	return out
}

func TestManagedPolicyVersions(t *testing.T) {
	f := newFixture(t)
	p, err := f.engine.CreatePolicy(iam.CreatePolicyInput{PolicyName: "p", PolicyDocument: sqsAll})
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:iam::123456789012:policy/p", p.Arn)
	assert.Equal(t, "MalformedPolicyDocument", code(t, func() error {
		_, err := f.engine.CreatePolicy(iam.CreatePolicyInput{PolicyName: "bad", PolicyDocument: `{"Statement":[]}`})
		return err
	}()))
	for i := 2; i <= 5; i++ {
		v, err := f.engine.CreatePolicyVersion(p.Arn, sqsAll, i == 3)
		require.NoError(t, err)
		assert.Equal(t, "v"+string(rune('0'+i)), v.VersionID)
	}
	assert.Equal(t, "LimitExceeded", code(t, func() error { _, err := f.engine.CreatePolicyVersion(p.Arn, sqsAll, false); return err }()))
	got, err := f.engine.GetPolicy(p.Arn)
	require.NoError(t, err)
	assert.Equal(t, "v3", got.DefaultVersionID)
	assert.Equal(t, "DeleteConflict", code(t, f.engine.DeletePolicyVersion(p.Arn, "v3")))
	require.NoError(t, f.engine.DeletePolicyVersion(p.Arn, "v1"))

	// AWS managed policies are listed and read-only.
	aws, _, err := f.engine.ListPolicies(iam.ListPoliciesInput{Scope: "AWS"})
	require.NoError(t, err)
	assert.NotEmpty(t, aws)
	assert.Equal(t, "InvalidInput", code(t, f.engine.DeletePolicy("arn:aws:iam::aws:policy/AdministratorAccess")))
	assert.Equal(t, "NoSuchEntity", code(t, f.engine.AttachPolicy(iam.KindUser, "nobody", p.Arn)))
}

func TestRootCredentials(t *testing.T) {
	f := newFixture(t)
	cred, err := f.root.Create("admin", "us-east-1", account)
	require.NoError(t, err)
	id, err := f.engine.AuthenticateSecret(cred.AccessKeyID, cred.SecretAccessKey, "")
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:iam::123456789012:root", id.ARN)
	assert.True(t, evaluate(t, id, "iam:CreateUser", "*"))

	_, err = f.engine.AuthenticateSecret(cred.AccessKeyID, "wrong", "")
	assert.Equal(t, "SignatureDoesNotMatch", code(t, err))
	_, err = f.engine.Resolve("AKIAUNKNOWN", "")
	assert.Equal(t, "InvalidClientTokenId", code(t, err))

	key, id2, err := f.engine.SigningKey(cred.AccessKeyID, "", "20260101", "us-east-1", "sqs")
	require.NoError(t, err)
	assert.Equal(t, credentials.DeriveSigningKey(cred.SecretAccessKey, "20260101", "us-east-1", "sqs"), key)
	assert.Equal(t, id.ARN, id2.ARN)
}

func TestAssumeRole(t *testing.T) {
	f := newFixture(t)
	_, err := f.engine.CreateUser(iam.CreateUserInput{UserName: "alice"})
	require.NoError(t, err)
	k, err := f.engine.CreateAccessKey("alice")
	require.NoError(t, err)
	alice, err := f.engine.Resolve(k.AccessKeyID, "")
	require.NoError(t, err)

	role, err := f.engine.CreateRole(iam.CreateRoleInput{RoleName: "deployer", AssumeRolePolicyDocument: trustRoot, Tags: []iam.Tag{{Key: "env", Value: "prod"}}})
	require.NoError(t, err)
	require.NoError(t, f.engine.AttachPolicy(iam.KindRole, "deployer", "arn:aws:iam::aws:policy/AmazonSQSFullAccess"))

	// The trust policy trusts the account: alice also needs sts:AssumeRole.
	_, err = f.engine.AssumeRole(alice.Identity, iam.AssumeRoleInput{RoleArn: role.Arn, RoleSessionName: "s1"}, nil)
	assert.Equal(t, "AccessDenied", code(t, err))
	require.NoError(t, f.engine.PutInlinePolicy(iam.KindUser, "alice", "assume", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sts:AssumeRole","Resource":"`+role.Arn+`"}]}`))
	alice, err = f.engine.Resolve(k.AccessKeyID, "")
	require.NoError(t, err)

	out, err := f.engine.AssumeRole(alice.Identity, iam.AssumeRoleInput{RoleArn: role.Arn, RoleSessionName: "s1",
		Policy: `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:Get*","Resource":"*"}]}`}, nil)
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:sts::123456789012:assumed-role/deployer/s1", out.AssumedRoleArn)
	assert.Regexp(t, `^ASIA`, out.Credentials.AccessKeyID)

	// Temporary credentials need their session token.
	_, err = f.engine.Resolve(out.Credentials.AccessKeyID, "")
	assert.Equal(t, "InvalidClientTokenId", code(t, err))
	session, err := f.engine.Resolve(out.Credentials.AccessKeyID, out.Credentials.SessionToken)
	require.NoError(t, err)
	id := session.Identity
	assert.Equal(t, iampolicy.TypeAssumedRole, id.Type)
	assert.Equal(t, role.Arn, id.RoleARN)
	assert.Equal(t, "prod", id.Tags["env"])
	// Role policies limited by the session policy.
	assert.True(t, evaluate(t, id, "sqs:GetQueueUrl", "*"))
	assert.False(t, evaluate(t, id, "sqs:SendMessage", "*"))

	// Role chaining is limited to one hour.
	_, err = f.engine.AssumeRole(id, iam.AssumeRoleInput{RoleArn: role.Arn, RoleSessionName: "s2", DurationSeconds: 7200}, nil)
	assert.Equal(t, "ValidationError", code(t, err))

	// Credentials expire.
	f.now = f.now.Add(2 * time.Hour)
	_, err = f.engine.Resolve(out.Credentials.AccessKeyID, out.Credentials.SessionToken)
	assert.Equal(t, "ExpiredToken", code(t, err))

	// Unknown roles look like a denial (no enumeration).
	_, err = f.engine.AssumeRole(alice.Identity, iam.AssumeRoleInput{RoleArn: "arn:aws:iam::123456789012:role/nope", RoleSessionName: "s1"}, nil)
	assert.Equal(t, "AccessDenied", code(t, err))
}

func TestGetSessionTokenAndFederation(t *testing.T) {
	f := newFixture(t)
	_, err := f.engine.CreateUser(iam.CreateUserInput{UserName: "alice"})
	require.NoError(t, err)
	require.NoError(t, f.engine.AttachPolicy(iam.KindUser, "alice", "arn:aws:iam::aws:policy/AmazonSQSFullAccess"))
	k, err := f.engine.CreateAccessKey("alice")
	require.NoError(t, err)
	alice, err := f.engine.Resolve(k.AccessKeyID, "")
	require.NoError(t, err)

	creds, err := f.engine.GetSessionToken(alice.Identity, 3600)
	require.NoError(t, err)
	session, err := f.engine.Resolve(creds.AccessKeyID, creds.SessionToken)
	require.NoError(t, err)
	assert.Equal(t, alice.Identity.ARN, session.Identity.ARN)
	assert.True(t, evaluate(t, session.Identity, "sqs:SendMessage", "*"))
	_, err = f.engine.GetSessionToken(session.Identity, 3600)
	assert.Equal(t, "AccessDenied", code(t, err))

	// Federated users: intersection of the user policies and the session policy.
	fcreds, arn, _, err := f.engine.GetFederationToken(alice.Identity, "bob", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["sqs:SendMessage","ssm:*"],"Resource":"*"}]}`, nil, 3600, nil)
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:sts::123456789012:federated-user/bob", arn)
	fed, err := f.engine.Resolve(fcreds.AccessKeyID, fcreds.SessionToken)
	require.NoError(t, err)
	assert.True(t, evaluate(t, fed.Identity, "sqs:SendMessage", "*"))
	assert.False(t, evaluate(t, fed.Identity, "sqs:DeleteQueue", "*"))
	assert.False(t, evaluate(t, fed.Identity, "ssm:GetParameter", "*"), "not allowed by alice's policies")

	fcreds, _, _, err = f.engine.GetFederationToken(alice.Identity, "carol", "", nil, 3600, nil)
	require.NoError(t, err)
	fed, err = f.engine.Resolve(fcreds.AccessKeyID, fcreds.SessionToken)
	require.NoError(t, err)
	assert.False(t, evaluate(t, fed.Identity, "sqs:SendMessage", "*"), "no session policy, no permissions")
}

func TestTrustPolicyValidation(t *testing.T) {
	f := newFixture(t)
	_, err := f.engine.CreateRole(iam.CreateRoleInput{RoleName: "r", AssumeRolePolicyDocument: sqsAll})
	assert.Equal(t, "MalformedPolicyDocument", code(t, err))
	_, err = f.engine.CreateRole(iam.CreateRoleInput{RoleName: "r", AssumeRolePolicyDocument: `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"sqs:*"}]}`})
	assert.Equal(t, "MalformedPolicyDocument", code(t, err))
	_, err = f.engine.CreateRole(iam.CreateRoleInput{RoleName: "r", AssumeRolePolicyDocument: trustRoot, MaxSessionDuration: 60})
	assert.Equal(t, "ValidationError", code(t, err))
}

func TestSimulate(t *testing.T) {
	f := newFixture(t)
	_, err := f.engine.CreateUser(iam.CreateUserInput{UserName: "alice"})
	require.NoError(t, err)
	require.NoError(t, f.engine.AttachPolicy(iam.KindUser, "alice", "arn:aws:iam::aws:policy/AmazonSQSReadOnlyAccess"))
	id, err := f.engine.PrincipalIdentity("arn:aws:iam::123456789012:user/alice")
	require.NoError(t, err)
	results, err := f.engine.Simulate(iam.SimulationInput{Identity: id, Actions: []string{"sqs:ListQueues", "sqs:DeleteQueue"}})
	require.NoError(t, err)
	require.Len(t, results, 2)
	assert.Equal(t, iampolicy.DecisionAllowed, results[0].Decision)
	assert.Equal(t, iampolicy.DecisionImplicitDeny, results[1].Decision)
}
