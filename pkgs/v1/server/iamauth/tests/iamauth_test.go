package tests

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	"github.com/tguidoux/openaws/pkgs/v1/server/middleware"
)

const (
	account = "123456789012"
	token   = "shared-openaws-token"
)

type fixture struct {
	engine *iam.Engine
	server *httptest.Server
	calls  atomic.Int32
	key    *iam.AccessKey
}

// newFixture runs an OpenIAM internal API with a user "alice" and an access key.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{engine: iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: account})}
	_, err := f.engine.CreateUser(iam.CreateUserInput{UserName: "alice"})
	require.NoError(t, err)
	f.key, err = f.engine.CreateAccessKey("alice")
	require.NoError(t, err)
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	h := iamauth.NewHandler(token, f.engine, log)
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(f.server.Close)
	return f
}

func TestHandlerRequiresToken(t *testing.T) {
	f := newFixture(t)
	for _, tok := range []string{"", "wrong"} {
		_, err := iamauth.NewClient(iamauth.Config{URL: f.server.URL, CacheSeconds: -1}, tok).
			AuthenticateSecret(context.Background(), f.key.AccessKeyID, f.key.SecretAccessKey, "")
		require.Error(t, err)
		var ae *middleware.AuthError
		assert.False(t, errors.As(err, &ae), "a token failure is a transport error, not a client rejection")
	}

	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	rec := httptest.NewRecorder()
	iamauth.NewHandler("", f.engine, log).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, iamauth.InternalPathPrefix+"authenticate", strings.NewReader("{}")))
	assert.Equal(t, http.StatusNotFound, rec.Code, "the internal API is off without a token")
}

func TestClientResolvesSigningKeyAndIdentity(t *testing.T) {
	f := newFixture(t)
	c := iamauth.NewClient(iamauth.Config{URL: f.server.URL}, token)

	key, id, err := c.SigningKey(context.Background(), f.key.AccessKeyID, "", "20250101", "us-east-1", "sqs")
	require.NoError(t, err)
	assert.Equal(t, credentials.DeriveSigningKey(f.key.SecretAccessKey, "20250101", "us-east-1", "sqs"), key)
	assert.Equal(t, "arn:aws:iam::"+account+":user/alice", id.ARN)

	_, _, err = c.SigningKey(context.Background(), f.key.AccessKeyID, "", "20250101", "us-east-1", "sqs")
	require.NoError(t, err)
	assert.Equal(t, int32(1), f.calls.Load(), "successful lookups are cached")

	_, _, err = c.SigningKey(context.Background(), "AKIAUNKNOWN000000000", "", "20250101", "us-east-1", "sqs")
	var ae *middleware.AuthError
	require.True(t, errors.As(err, &ae))
	assert.Equal(t, "InvalidClientTokenId", ae.Code)

	_, err = c.AuthenticateSecret(context.Background(), f.key.AccessKeyID, "wrong", "")
	require.True(t, errors.As(err, &ae))
}

func TestClientFailsClosedWhenOpenIAMIsDown(t *testing.T) {
	c := iamauth.NewClient(iamauth.Config{URL: "http://127.0.0.1:1"}, token)
	_, _, err := c.SigningKey(context.Background(), "AKIA", "", "20250101", "us-east-1", "sqs")
	require.Error(t, err)
	var ae *middleware.AuthError
	assert.False(t, errors.As(err, &ae))
}

func queueTarget(policy string) iamauth.Mapper {
	return func(r *http.Request, body []byte) (*iamauth.Target, error) {
		return &iamauth.Target{Action: "SendMessage", Resources: []iamauth.Resource{{
			ARN: "arn:aws:sqs:us-east-1:" + account + ":orders", Policy: policy, Tags: map[string]string{"env": "prod"},
		}}}, nil
	}
}

func identity(t *testing.T, f *fixture) *iampolicy.Identity {
	t.Helper()
	id, err := f.engine.AuthenticateSecret(f.key.AccessKeyID, f.key.SecretAccessKey, "")
	require.NoError(t, err)
	return id
}

func TestAuthorizerIdentityPolicies(t *testing.T) {
	f := newFixture(t)
	a := &iamauth.Authorizer{Service: "sqs", Account: account, Map: queueTarget("")}
	r := httptest.NewRequest(http.MethodPost, "/", nil)

	err := a.Authorize(r, nil, identity(t, f))
	var ae *middleware.AuthError
	require.True(t, errors.As(err, &ae), "no policy: implicit deny")
	assert.Equal(t, "AccessDenied", ae.Code)
	assert.Contains(t, ae.Message, "sqs:SendMessage")

	require.NoError(t, f.engine.PutInlinePolicy(iam.KindUser, "alice", "prod-queues", `{"Version":"2012-10-17","Statement":[
		{"Effect":"Allow","Action":"sqs:Send*","Resource":"arn:aws:sqs:*:*:*",
		 "Condition":{"StringEquals":{"aws:ResourceTag/env":"prod"}}}]}`))
	assert.NoError(t, a.Authorize(r, nil, identity(t, f)))

	require.NoError(t, f.engine.PutInlinePolicy(iam.KindUser, "alice", "deny-orders", `{"Version":"2012-10-17","Statement":[
		{"Effect":"Deny","Action":"sqs:*","Resource":"arn:aws:sqs:us-east-1:`+account+`:orders"}]}`))
	assert.Error(t, a.Authorize(r, nil, identity(t, f)), "explicit deny wins")

	assert.NoError(t, a.Authorize(r, nil, nil), "auth disabled: no identity, no check")
}

func TestAuthorizerResourcePolicyGrant(t *testing.T) {
	f := newFixture(t)
	policy := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",
		"Principal":{"AWS":"arn:aws:iam::` + account + `:user/alice"},"Action":"sqs:SendMessage","Resource":"*"}]}`
	a := &iamauth.Authorizer{Service: "sqs", Account: account, Map: queueTarget(policy)}
	assert.NoError(t, a.Authorize(httptest.NewRequest(http.MethodPost, "/", nil), nil, identity(t, f)),
		"a queue policy naming the user grants access on its own")
}

func TestEnforcementCheckKey(t *testing.T) {
	f := newFixture(t)
	enf := iamauth.Setup(iamauth.Options{Token: token, Config: iamauth.Config{URL: f.server.URL, CacheSeconds: -1}, Service: "cloudwatch", Account: account,
		Map: func(*http.Request, []byte) (*iamauth.Target, error) { return nil, nil }})
	require.True(t, enf.Enabled())

	_, err := enf.CheckKey(context.Background(), nil, f.key.AccessKeyID, f.key.SecretAccessKey, "", "PutMetricData", "*", nil)
	assert.Error(t, err)

	require.NoError(t, f.engine.AttachPolicy(iam.KindUser, "alice", "arn:aws:iam::aws:policy/CloudWatchFullAccess"))
	id, err := enf.CheckKey(context.Background(), nil, f.key.AccessKeyID, f.key.SecretAccessKey, "", "PutMetricData", "*", nil)
	require.NoError(t, err)
	assert.Equal(t, account, id.Account)

	assert.Nil(t, iamauth.Setup(iamauth.Options{}), "no URL: OpenIAM is off")
	var none *iamauth.Enforcement
	assert.False(t, none.Enabled())
}

func TestAuthorizerPerResourceAction(t *testing.T) {
	f := newFixture(t)
	a := &iamauth.Authorizer{Service: "s3", Account: account, Map: func(*http.Request, []byte) (*iamauth.Target, error) {
		return &iamauth.Target{Action: "PutObject", Resources: []iamauth.Resource{
			{ARN: "arn:aws:s3:::dst/k"},
			{ARN: "arn:aws:s3:::src/k", Action: "GetObject"},
		}}, nil
	}}
	r := httptest.NewRequest(http.MethodPut, "/", nil)

	require.NoError(t, f.engine.PutInlinePolicy(iam.KindUser, "alice", "put", `{"Version":"2012-10-17","Statement":[
		{"Effect":"Allow","Action":"s3:PutObject","Resource":"*"}]}`))
	err := a.Authorize(r, nil, identity(t, f))
	var ae *middleware.AuthError
	require.True(t, errors.As(err, &ae), "the resource action is checked, not the request action")
	assert.Contains(t, ae.Message, "s3:GetObject")
	assert.Contains(t, ae.Message, "arn:aws:s3:::src/k")

	require.NoError(t, f.engine.PutInlinePolicy(iam.KindUser, "alice", "get", `{"Version":"2012-10-17","Statement":[
		{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::src/*"}]}`))
	assert.NoError(t, a.Authorize(r, nil, identity(t, f)))
}

func TestAuthorizerCheckAnonymous(t *testing.T) {
	a := &iamauth.Authorizer{Service: "s3", Account: account}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	doc := func(stmts string) string { return `{"Version":"2012-10-17","Statement":[` + stmts + `]}` }
	for _, tc := range []struct {
		name, policy string
		allowed      bool
	}{
		{"Principal * allows", doc(`{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::b/*"}`), true},
		{"Principal AWS:* allows", doc(`{"Effect":"Allow","Principal":{"AWS":"*"},"Action":"s3:Get*","Resource":"*"}`), true},
		{"no policy denies", "", false},
		{"invalid policy denies", "{", false},
		{"other action denies", doc(`{"Effect":"Allow","Principal":"*","Action":"s3:PutObject","Resource":"*"}`), false},
		{"other resource denies", doc(`{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::other/*"}`), false},
		{"account principal denies", doc(`{"Effect":"Allow","Principal":{"AWS":"` + account + `"},"Action":"s3:GetObject","Resource":"*"}`), false},
		{"user principal denies", doc(`{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::` + account + `:user/alice"},"Action":"s3:GetObject","Resource":"*"}`), false},
		{"explicit deny wins", doc(`{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"*"},
			{"Effect":"Deny","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::b/k"}`), false},
		{"conditions apply", doc(`{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"*",
			"Condition":{"IpAddress":{"aws:SourceIp":"10.0.0.0/8"}}}`), false},
	} {
		err := a.CheckAnonymous(r, "GetObject", []iamauth.Resource{{ARN: "arn:aws:s3:::b/k", Policy: tc.policy}}, nil)
		if tc.allowed {
			assert.NoError(t, err, tc.name)
			continue
		}
		var ae *middleware.AuthError
		require.True(t, errors.As(err, &ae), tc.name)
		assert.Equal(t, "AccessDenied", ae.Code, tc.name)
		assert.Contains(t, ae.Message, "User: anonymous is not authorized to perform: s3:GetObject on resource: arn:aws:s3:::b/k", tc.name)
	}
}

func TestEnforcementResolveIdentity(t *testing.T) {
	f := newFixture(t)
	enf := iamauth.Setup(iamauth.Options{Token: token, Config: iamauth.Config{URL: f.server.URL, CacheSeconds: -1}, Service: "ecr", Account: account,
		Map: func(*http.Request, []byte) (*iamauth.Target, error) { return nil, nil }})

	id, err := enf.ResolveIdentity(context.Background(), f.key.AccessKeyID, "", "us-east-1", "ecr")
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:iam::"+account+":user/alice", id.ARN)
	assert.Error(t, enf.CheckIdentity(nil, id, "PutImage", []iamauth.Resource{{ARN: "arn:aws:ecr:us-east-1:" + account + ":repository/app"}}, nil))

	_, err = enf.ResolveIdentity(context.Background(), "AKIAUNKNOWN", "", "us-east-1", "ecr")
	var ae *middleware.AuthError
	assert.True(t, errors.As(err, &ae), "an unknown key is a client rejection: %v", err)
}
