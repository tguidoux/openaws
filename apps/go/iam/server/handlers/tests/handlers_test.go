package tests

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/iam/server/handlers"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/iam"
)

const account = "123456789012"

func newHandler(t *testing.T) (*iam.Engine, *handlers.Handler) {
	t.Helper()
	engine := iam.New(memory.New(), iam.Options{Region: "us-east-1", AccountID: account})
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	return engine, handlers.NewHandler(engine, log)
}

// call posts a Query request, as the identity of accessKeyID (root when "").
func call(t *testing.T, engine *iam.Engine, h http.Handler, accessKeyID string, params url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(params.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if accessKeyID != "" {
		p, err := engine.Resolve(accessKeyID, "")
		require.NoError(t, err)
		req = req.WithContext(iampolicy.WithIdentity(req.Context(), p.Identity))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func iamParams(action string, kv ...string) url.Values {
	v := url.Values{"Action": {action}, "Version": {"2010-05-08"}}
	for i := 0; i+1 < len(kv); i += 2 {
		v.Set(kv[i], kv[i+1])
	}
	return v
}

func TestCreateUserReturnsIAMXML(t *testing.T) {
	engine, h := newHandler(t)
	rec := call(t, engine, h, "", iamParams("CreateUser", "UserName", "alice", "Tags.member.1.Key", "team", "Tags.member.1.Value", "core"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := rec.Body.String()
	assert.Contains(t, body, `<CreateUserResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">`)
	assert.Contains(t, body, "<UserName>alice</UserName>")
	assert.Contains(t, body, "<Arn>arn:aws:iam::"+account+":user/alice</Arn>")

	rec = call(t, engine, h, "", iamParams("CreateUser", "UserName", "alice"))
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "<Code>EntityAlreadyExists</Code>")
}

func TestNonRootUserNeedsIAMPermissions(t *testing.T) {
	engine, h := newHandler(t)
	_, err := engine.CreateUser(iam.CreateUserInput{UserName: "bob"})
	require.NoError(t, err)
	key, err := engine.CreateAccessKey("bob")
	require.NoError(t, err)

	rec := call(t, engine, h, key.AccessKeyID, iamParams("ListUsers"))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "<Code>AccessDenied</Code>")
	assert.Contains(t, rec.Body.String(), "iam:ListUsers")

	rec = call(t, engine, h, "", iamParams("AttachUserPolicy", "UserName", "bob", "PolicyArn", "arn:aws:iam::aws:policy/IAMReadOnlyAccess"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = call(t, engine, h, key.AccessKeyID, iamParams("ListUsers"))
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "<UserName>bob</UserName>")
	rec = call(t, engine, h, key.AccessKeyID, iamParams("CreateUser", "UserName", "eve"))
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestGetCallerIdentityNeedsNoPermission(t *testing.T) {
	engine, h := newHandler(t)
	_, err := engine.CreateUser(iam.CreateUserInput{UserName: "carol"})
	require.NoError(t, err)
	key, err := engine.CreateAccessKey("carol")
	require.NoError(t, err)

	rec := call(t, engine, h, key.AccessKeyID, url.Values{"Action": {"GetCallerIdentity"}, "Version": {"2011-06-15"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := rec.Body.String()
	assert.Contains(t, body, `xmlns="https://sts.amazonaws.com/doc/2011-06-15/"`)
	assert.Contains(t, body, "<Arn>arn:aws:iam::"+account+":user/carol</Arn>")
	assert.Contains(t, body, "<Account>"+account+"</Account>")
}

func TestPolicyDocumentsAreURLEncoded(t *testing.T) {
	engine, h := newHandler(t)
	doc := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sqs:*","Resource":"*"}]}`
	rec := call(t, engine, h, "", iamParams("CreatePolicy", "PolicyName", "sqs-all", "PolicyDocument", doc))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = call(t, engine, h, "", iamParams("GetPolicyVersion", "PolicyArn", "arn:aws:iam::"+account+":policy/sqs-all", "VersionId", "v1"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "<Document>"+url.QueryEscape(doc)+"</Document>")

	rec = call(t, engine, h, "", iamParams("CreatePolicy", "PolicyName", "bad", "PolicyDocument", `{"Statement":[]}`))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "<Code>MalformedPolicyDocument</Code>")
}

func TestInstanceProfilesXML(t *testing.T) {
	engine, h := newHandler(t)
	trust := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"ec2.amazonaws.com"},"Action":"sts:AssumeRole"}]}`
	rec := call(t, engine, h, "", iamParams("CreateRole", "RoleName", "web", "AssumeRolePolicyDocument", trust))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec = call(t, engine, h, "", iamParams("CreateInstanceProfile", "InstanceProfileName", "web-profile", "Path", "/app/",
		"Tags.member.1.Key", "env", "Tags.member.1.Value", "dev"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := rec.Body.String()
	assert.Contains(t, body, `<CreateInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">`)
	assert.Contains(t, body, "<Arn>arn:aws:iam::"+account+":instance-profile/app/web-profile</Arn>")
	assert.Regexp(t, `<InstanceProfileId>AIPA[A-Z2-7]{17}</InstanceProfileId>`, body)
	assert.Contains(t, body, "<Roles></Roles>")

	rec = call(t, engine, h, "", iamParams("AddRoleToInstanceProfile", "InstanceProfileName", "web-profile", "RoleName", "web"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = call(t, engine, h, "", iamParams("ListInstanceProfilesForRole", "RoleName", "web"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body = rec.Body.String()
	assert.Contains(t, body, "<InstanceProfiles><member>")
	assert.Contains(t, body, "<Roles><member><Path>/</Path><RoleName>web</RoleName>")
	assert.Contains(t, body, "<IsTruncated>false</IsTruncated>")

	rec = call(t, engine, h, "", iamParams("DeleteRole", "RoleName", "web"))
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), "<Code>DeleteConflict</Code>")
	rec = call(t, engine, h, "", iamParams("ListInstanceProfileTags", "InstanceProfileName", "web-profile"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "<Key>env</Key>")
	rec = call(t, engine, h, "", iamParams("GetInstanceProfile", "InstanceProfileName", "missing"))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "<Code>NoSuchEntity</Code>")
}

func TestInstanceProfileActionsAreAuthorized(t *testing.T) {
	engine, h := newHandler(t)
	_, err := engine.CreateUser(iam.CreateUserInput{UserName: "bob"})
	require.NoError(t, err)
	key, err := engine.CreateAccessKey("bob")
	require.NoError(t, err)
	require.NoError(t, engine.PutInlinePolicy(iam.KindUser, "bob", "profiles",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"iam:CreateInstanceProfile","Resource":"arn:aws:iam::`+account+`:instance-profile/allowed"}]}`))

	rec := call(t, engine, h, key.AccessKeyID, iamParams("CreateInstanceProfile", "InstanceProfileName", "allowed"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = call(t, engine, h, key.AccessKeyID, iamParams("CreateInstanceProfile", "InstanceProfileName", "denied"))
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Contains(t, rec.Body.String(), "iam:CreateInstanceProfile")
}
