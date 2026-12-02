package tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
)

const account = "123456789012"

var alice = iampolicy.Caller{ARN: "arn:aws:iam::123456789012:user/alice", Account: account}

func parse(t *testing.T, text string, kind iampolicy.Kind) *iampolicy.Document {
	t.Helper()
	d, err := iampolicy.Parse(text, kind)
	require.NoError(t, err)
	return d
}

func TestParseAcceptsSingleStatementAndStrings(t *testing.T) {
	d := parse(t, `{"Version":"2012-10-17","Statement":{"Effect":"Allow","Action":"sqs:*","Resource":"*"}}`, iampolicy.IdentityPolicy)
	require.Len(t, d.Statement, 1)
	assert.Equal(t, iampolicy.Values{"sqs:*"}, d.Statement[0].Action)
}

func TestParseRejectsInvalidDocuments(t *testing.T) {
	cases := map[string]string{
		"syntax":           `{`,
		"no version":       `{"Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`,
		"bad effect":       `{"Version":"2012-10-17","Statement":[{"Effect":"Maybe","Action":"s3:*","Resource":"*"}]}`,
		"no action":        `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Resource":"*"}]}`,
		"action and not":   `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","NotAction":"s3:Get","Resource":"*"}]}`,
		"no vendor":        `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"GetObject","Resource":"*"}]}`,
		"principal":        `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:*","Resource":"*"}]}`,
		"no resource":      `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*"}]}`,
		"bad resource":     `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"bucket"}]}`,
		"bad condition":    `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*","Condition":{"StringMaybe":{"a":"b"}}}]}`,
		"duplicate sid":    `{"Version":"2012-10-17","Statement":[{"Sid":"A","Effect":"Allow","Action":"s3:*","Resource":"*"},{"Sid":"A","Effect":"Allow","Action":"s3:*","Resource":"*"}]}`,
		"empty statements": `{"Version":"2012-10-17","Statement":[]}`,
		"unknown version":  `{"Version":"2020-01-01","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`,
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := iampolicy.Parse(text, iampolicy.IdentityPolicy)
			var malformed *iampolicy.MalformedError
			assert.ErrorAs(t, err, &malformed)
		})
	}
}

func TestParseResourcePolicyRequiresPrincipal(t *testing.T) {
	_, err := iampolicy.Parse(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:*","Resource":"*"}]}`, iampolicy.ResourcePolicy)
	assert.Error(t, err)
	parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"123456789012"},"Action":"sts:AssumeRole"}]}`, iampolicy.ResourcePolicy)
}

func TestWildcardMatch(t *testing.T) {
	assert.True(t, iampolicy.WildcardMatch("sqs:*", "sqs:SendMessage"))
	assert.True(t, iampolicy.WildcardMatch("sqs:Send?essage", "sqs:SendMessage"))
	assert.True(t, iampolicy.WildcardMatch("*Message*", "sqs:SendMessageBatch"))
	assert.False(t, iampolicy.WildcardMatch("sqs:Get*", "sqs:SendMessage"))
	assert.True(t, iampolicy.MatchARN("arn:aws:sqs:*:123456789012:orders-*", "arn:aws:sqs:us-east-1:123456789012:orders-eu"))
	assert.False(t, iampolicy.MatchARN("arn:aws:sqs:*:*:orders", "arn:aws:sns:us-east-1:123456789012:orders"))
	assert.True(t, iampolicy.MatchARN("arn:aws:ssm:*:*:parameter/app/*", "arn:aws:ssm:us-east-1:1:parameter/app/db/password"))
}

func TestEvaluateImplicitDenyAllowAndExplicitDeny(t *testing.T) {
	allow := parse(t, `{"Version":"2012-10-17","Statement":[{"Sid":"Queues","Effect":"Allow","Action":"sqs:*","Resource":"arn:aws:sqs:*:123456789012:*"}]}`, iampolicy.IdentityPolicy)
	deny := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"sqs:DeleteQueue","Resource":"*"}]}`, iampolicy.IdentityPolicy)
	req := iampolicy.Request{Principal: alice, Action: "sqs:SendMessage", Resource: "arn:aws:sqs:us-east-1:123456789012:orders"}

	assert.Equal(t, iampolicy.DecisionImplicitDeny, iampolicy.Evaluate(req, iampolicy.Policies{}).Decision)

	res := iampolicy.Evaluate(req, iampolicy.Policies{Identity: []*iampolicy.Document{allow, deny}})
	assert.True(t, res.Allowed())
	assert.Equal(t, []string{"identity: Queues"}, res.Matched)

	req.Action = "sqs:DeleteQueue"
	assert.Equal(t, iampolicy.DecisionExplicitDeny, iampolicy.Evaluate(req, iampolicy.Policies{Identity: []*iampolicy.Document{allow, deny}}).Decision)

	// Actions are case-insensitive.
	req.Action = "SQS:sendmessage"
	assert.True(t, iampolicy.Evaluate(req, iampolicy.Policies{Identity: []*iampolicy.Document{allow}}).Allowed())
}

func TestEvaluateNotActionAndNotResource(t *testing.T) {
	d := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","NotAction":"iam:*","NotResource":"arn:aws:sqs:*:*:secret"}]}`, iampolicy.IdentityPolicy)
	p := iampolicy.Policies{Identity: []*iampolicy.Document{d}}
	ok := iampolicy.Request{Principal: alice, Action: "sqs:SendMessage", Resource: "arn:aws:sqs:us-east-1:1:public"}
	assert.True(t, iampolicy.Evaluate(ok, p).Allowed())
	ok.Resource = "arn:aws:sqs:us-east-1:1:secret"
	assert.False(t, iampolicy.Evaluate(ok, p).Allowed())
	ok.Action, ok.Resource = "iam:CreateUser", "*"
	assert.False(t, iampolicy.Evaluate(ok, p).Allowed())
}

func TestEvaluatePermissionsBoundaryAndSessionPolicies(t *testing.T) {
	admin := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`, iampolicy.IdentityPolicy)
	sqsOnly := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:*","Resource":"*"}]}`, iampolicy.IdentityPolicy)
	req := iampolicy.Request{Principal: alice, Action: "ssm:GetParameter", Resource: "*"}

	assert.False(t, iampolicy.Evaluate(req, iampolicy.Policies{Identity: []*iampolicy.Document{admin}, Boundary: sqsOnly}).Allowed())
	assert.False(t, iampolicy.Evaluate(req, iampolicy.Policies{Identity: []*iampolicy.Document{admin}, Session: []*iampolicy.Document{sqsOnly}}).Allowed())
	req.Action = "sqs:ListQueues"
	assert.True(t, iampolicy.Evaluate(req, iampolicy.Policies{Identity: []*iampolicy.Document{admin}, Boundary: sqsOnly}).Allowed())
	// A boundary never grants on its own.
	assert.False(t, iampolicy.Evaluate(req, iampolicy.Policies{Boundary: sqsOnly}).Allowed())
	// Federated users get nothing without a session policy.
	assert.False(t, iampolicy.Evaluate(req, iampolicy.Policies{Identity: []*iampolicy.Document{admin}, SessionRequired: true}).Allowed())
}

func TestEvaluateResourcePolicies(t *testing.T) {
	queue := "arn:aws:sqs:us-east-1:123456789012:orders"
	toAlice := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::123456789012:user/alice"},"Action":"sqs:SendMessage","Resource":"*"}]}`, iampolicy.ResourcePolicy)
	toAccount := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"123456789012"},"Action":"sqs:SendMessage","Resource":"*"}]}`, iampolicy.ResourcePolicy)
	identity := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:SendMessage","Resource":"*"}]}`, iampolicy.IdentityPolicy)
	req := iampolicy.Request{Principal: alice, Action: "sqs:SendMessage", Resource: queue, ResourceAccount: account}

	// Same account: a grant to the user is enough on its own...
	assert.True(t, iampolicy.Evaluate(req, iampolicy.Policies{Resource: toAlice}).Allowed())
	// ...a grant to the account delegates to identity policies.
	assert.False(t, iampolicy.Evaluate(req, iampolicy.Policies{Resource: toAccount}).Allowed())
	assert.True(t, iampolicy.Evaluate(req, iampolicy.Policies{Resource: toAccount, Identity: []*iampolicy.Document{identity}}).Allowed())

	// Cross account: both sides must allow.
	bob := iampolicy.Caller{ARN: "arn:aws:iam::999999999999:user/bob", Account: "999999999999"}
	toBob := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"999999999999"},"Action":"sqs:*","Resource":"*"}]}`, iampolicy.ResourcePolicy)
	cross := iampolicy.Request{Principal: bob, Action: "sqs:SendMessage", Resource: queue, ResourceAccount: account}
	assert.False(t, iampolicy.Evaluate(cross, iampolicy.Policies{Identity: []*iampolicy.Document{identity}}).Allowed())
	assert.False(t, iampolicy.Evaluate(cross, iampolicy.Policies{Resource: toBob}).Allowed())
	assert.True(t, iampolicy.Evaluate(cross, iampolicy.Policies{Resource: toBob, Identity: []*iampolicy.Document{identity}}).Allowed())

	// An explicit deny in the resource policy wins.
	denyAll := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Principal":"*","Action":"sqs:*","Resource":"*"}]}`, iampolicy.ResourcePolicy)
	assert.Equal(t, iampolicy.DecisionExplicitDeny, iampolicy.Evaluate(req, iampolicy.Policies{Resource: denyAll, Identity: []*iampolicy.Document{identity}}).Decision)
}

func TestEvaluateTrustPolicy(t *testing.T) {
	trust := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::123456789012:user/alice"},"Action":"sts:AssumeRole"}]}`, iampolicy.ResourcePolicy)
	req := iampolicy.Request{Principal: alice, Action: "sts:AssumeRole", Resource: "arn:aws:iam::123456789012:role/r", RequireResourcePolicy: true}
	assert.True(t, iampolicy.Evaluate(req, iampolicy.Policies{Resource: trust}).Allowed())

	root := iampolicy.Caller{ARN: "arn:aws:iam::123456789012:root", Account: account}
	req.Principal = root
	assert.False(t, iampolicy.Evaluate(req, iampolicy.Policies{Resource: trust}).Allowed(), "root still needs the trust policy")
}

func TestEvaluateRootUser(t *testing.T) {
	root := iampolicy.Caller{ARN: "arn:aws:iam::123456789012:root", Account: account}
	assert.True(t, iampolicy.Evaluate(iampolicy.Request{Principal: root, Action: "iam:CreateUser"}, iampolicy.Policies{}).Allowed())
}

func TestConditions(t *testing.T) {
	cases := []struct {
		name      string
		condition string
		ctx       iampolicy.Context
		want      bool
	}{
		{"StringEquals match", `{"StringEquals":{"aws:username":"alice"}}`, iampolicy.Context{"aws:username": {"alice"}}, true},
		{"StringEquals keys case-insensitive", `{"StringEquals":{"AWS:UserName":"alice"}}`, iampolicy.Context{"aws:username": {"alice"}}, true},
		{"StringEquals miss", `{"StringEquals":{"aws:username":"bob"}}`, iampolicy.Context{"aws:username": {"alice"}}, false},
		{"StringEquals OR values", `{"StringEquals":{"aws:username":["bob","alice"]}}`, iampolicy.Context{"aws:username": {"alice"}}, true},
		{"StringEquals missing key", `{"StringEquals":{"aws:username":"alice"}}`, iampolicy.Context{}, false},
		{"StringNotEquals missing key", `{"StringNotEquals":{"aws:username":"alice"}}`, iampolicy.Context{}, true},
		{"StringLike", `{"StringLike":{"sqs:QueueName":"orders-*"}}`, iampolicy.Context{"sqs:queuename": {"orders-eu"}}, true},
		{"StringEqualsIgnoreCase", `{"StringEqualsIgnoreCase":{"k":"ABC"}}`, iampolicy.Context{"k": {"abc"}}, true},
		{"IfExists missing", `{"StringEqualsIfExists":{"aws:ResourceTag/env":"dev"}}`, iampolicy.Context{}, true},
		{"IfExists present", `{"StringEqualsIfExists":{"aws:ResourceTag/env":"dev"}}`, iampolicy.Context{"aws:resourcetag/env": {"prod"}}, false},
		{"NumericLessThan", `{"NumericLessThan":{"n":"10"}}`, iampolicy.Context{"n": {"9"}}, true},
		{"NumericLessThan number literal", `{"NumericLessThan":{"n":10}}`, iampolicy.Context{"n": {"11"}}, false},
		{"DateGreaterThan", `{"DateGreaterThan":{"aws:CurrentTime":"2020-01-01T00:00:00Z"}}`, iampolicy.Context{"aws:currenttime": {"2026-01-01T00:00:00Z"}}, true},
		{"Bool", `{"Bool":{"aws:SecureTransport":true}}`, iampolicy.Context{"aws:securetransport": {"false"}}, false},
		{"IpAddress CIDR", `{"IpAddress":{"aws:SourceIp":"10.0.0.0/8"}}`, iampolicy.Context{"aws:sourceip": {"10.1.2.3"}}, true},
		{"NotIpAddress", `{"NotIpAddress":{"aws:SourceIp":["10.0.0.0/8","192.168.0.0/16"]}}`, iampolicy.Context{"aws:sourceip": {"10.1.2.3"}}, false},
		{"ArnLike", `{"ArnLike":{"aws:SourceArn":"arn:aws:sqs:*:*:orders"}}`, iampolicy.Context{"aws:sourcearn": {"arn:aws:sqs:us-east-1:1:orders"}}, true},
		{"Null true", `{"Null":{"aws:TokenIssueTime":"true"}}`, iampolicy.Context{}, true},
		{"Null false", `{"Null":{"aws:TokenIssueTime":"false"}}`, iampolicy.Context{}, false},
		{"ForAllValues subset", `{"ForAllValues:StringEquals":{"aws:TagKeys":["env","team"]}}`, iampolicy.Context{"aws:tagkeys": {"env"}}, true},
		{"ForAllValues extra", `{"ForAllValues:StringEquals":{"aws:TagKeys":["env"]}}`, iampolicy.Context{"aws:tagkeys": {"env", "owner"}}, false},
		{"ForAllValues absent", `{"ForAllValues:StringEquals":{"aws:TagKeys":["env"]}}`, iampolicy.Context{}, true},
		{"ForAnyValue", `{"ForAnyValue:StringEquals":{"aws:TagKeys":["env"]}}`, iampolicy.Context{"aws:tagkeys": {"owner", "env"}}, true},
		{"ForAnyValue absent", `{"ForAnyValue:StringEquals":{"aws:TagKeys":["env"]}}`, iampolicy.Context{}, false},
		{"multiple operators AND", `{"StringEquals":{"a":"1"},"StringLike":{"b":"x*"}}`, iampolicy.Context{"a": {"1"}, "b": {"y"}}, false},
		{"policy variable", `{"StringEquals":{"aws:ResourceTag/owner":"${aws:username}"}}`, iampolicy.Context{"aws:resourcetag/owner": {"alice"}, "aws:username": {"alice"}}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*","Condition":`+tc.condition+`}]}`, iampolicy.IdentityPolicy)
			res := iampolicy.Evaluate(iampolicy.Request{Principal: alice, Action: "s3:GetObject", Context: tc.ctx}, iampolicy.Policies{Identity: []*iampolicy.Document{d}})
			assert.Equal(t, tc.want, res.Allowed())
		})
	}
}

func TestPolicyVariablesInResource(t *testing.T) {
	d := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"ssm:GetParameter","Resource":"arn:aws:ssm:*:*:parameter/home/${aws:username}/*"}]}`, iampolicy.IdentityPolicy)
	p := iampolicy.Policies{Identity: []*iampolicy.Document{d}}
	req := iampolicy.Request{Principal: alice, Action: "ssm:GetParameter", Resource: "arn:aws:ssm:us-east-1:1:parameter/home/alice/token",
		Context: iampolicy.Context{"aws:username": {"alice"}}}
	assert.True(t, iampolicy.Evaluate(req, p).Allowed())
	req.Resource = "arn:aws:ssm:us-east-1:1:parameter/home/bob/token"
	assert.False(t, iampolicy.Evaluate(req, p).Allowed())
	req.Context = iampolicy.Context{}
	assert.False(t, iampolicy.Evaluate(req, p).Allowed(), "unresolved variables never match")
}

func TestDenyMessageNamesThePolicyTypeThatDenied(t *testing.T) {
	allowSQS := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:*","Resource":"*"}]}`, iampolicy.IdentityPolicy)
	readOnly := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:Get*","Resource":"*"}]}`, iampolicy.IdentityPolicy)
	denySend := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"sqs:SendMessage","Resource":"*"}]}`, iampolicy.IdentityPolicy)
	user := iampolicy.Caller{ARN: "arn:aws:iam::123456789012:user/dev", Account: "123456789012"}
	req := iampolicy.Request{Principal: user, Action: "sqs:SendMessage", Resource: "arn:aws:sqs:us-east-1:123456789012:q", ResourceAccount: "123456789012"}

	res := iampolicy.Evaluate(req, iampolicy.Policies{Identity: []*iampolicy.Document{allowSQS}, Boundary: readOnly})
	assert.Contains(t, res.DenyMessage(user.ARN, req.Action, req.Resource), "because no permissions boundary allows the sqs:SendMessage action")

	res = iampolicy.Evaluate(req, iampolicy.Policies{Identity: []*iampolicy.Document{allowSQS}, Session: []*iampolicy.Document{readOnly}})
	assert.Contains(t, res.DenyMessage(user.ARN, req.Action, req.Resource), "no session policy")

	res = iampolicy.Evaluate(req, iampolicy.Policies{Identity: []*iampolicy.Document{allowSQS}, Boundary: denySend})
	assert.Contains(t, res.DenyMessage(user.ARN, req.Action, req.Resource), "with an explicit deny in a permissions boundary")

	res = iampolicy.Evaluate(req, iampolicy.Policies{})
	assert.Contains(t, res.DenyMessage(user.ARN, req.Action, req.Resource), "no identity-based policy")
}

func TestEvaluateFederatedTrustPolicy(t *testing.T) {
	const provider = "arn:aws:iam::123456789012:oidc-provider/k8s.example.com"
	trust := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
		"Principal":{"Federated":"`+provider+`"},"Action":"sts:AssumeRoleWithWebIdentity",
		"Condition":{"StringEquals":{"k8s.example.com:aud":"sts.amazonaws.com"},
		"StringLike":{"k8s.example.com:sub":"system:serviceaccount:arc-runners:*"}}}]}`, iampolicy.ResourcePolicy)
	ctx := func(sub string) iampolicy.Context {
		c := iampolicy.Context{}
		c.Set("k8s.example.com:sub", sub)
		c.Set("k8s.example.com:aud", "sts.amazonaws.com")
		return c
	}
	req := iampolicy.Request{
		Principal: iampolicy.Caller{Federated: provider}, Action: "sts:AssumeRoleWithWebIdentity",
		Resource: "arn:aws:iam::123456789012:role/r", RequireResourcePolicy: true,
		Context: ctx("system:serviceaccount:arc-runners:ci-deployer"),
	}
	assert.True(t, iampolicy.Evaluate(req, iampolicy.Policies{Resource: trust}).Allowed())

	wrongSub := req
	wrongSub.Context = ctx("system:serviceaccount:default:default")
	assert.False(t, iampolicy.Evaluate(wrongSub, iampolicy.Policies{Resource: trust}).Allowed())

	wrongProvider := req
	wrongProvider.Principal = iampolicy.Caller{Federated: "arn:aws:iam::123456789012:oidc-provider/other"}
	assert.False(t, iampolicy.Evaluate(wrongProvider, iampolicy.Policies{Resource: trust}).Allowed())

	awsTrust := parse(t, `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::123456789012:root"},"Action":"sts:AssumeRoleWithWebIdentity"}]}`, iampolicy.ResourcePolicy)
	assert.False(t, iampolicy.Evaluate(req, iampolicy.Policies{Resource: awsTrust}).Allowed())

	assert.False(t, iampolicy.Evaluate(iampolicy.Request{Principal: alice, Action: "sts:AssumeRoleWithWebIdentity",
		Resource: req.Resource, RequireResourcePolicy: true, Context: req.Context}, iampolicy.Policies{Resource: trust}).Allowed(),
		"a non-federated caller never matches a Federated principal")
}
