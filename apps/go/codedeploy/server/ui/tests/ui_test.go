package tests

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/codedeploy/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/iampolicy"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/iamauth"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

func newUIServer(t *testing.T) *ui.Server {
	t.Helper()
	srv, _ := newUIServerWithEngine(t)
	return srv
}

func newUIServerWithEngine(t *testing.T) (*ui.Server, *codedeploy.Engine) {
	t.Helper()
	engine, err := codedeploy.New(memory.New(), codedeploy.Options{Region: "us-east-1", AccountID: "123456789012"})
	require.NoError(t, err)
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	return openUI(ui.NewServer(0, engine, credentials.NewMemoryCredentialStore(), "http://localhost:9390",
		"us-east-1", "123456789012", true, nil, log)), engine
}

func TestApproveDeployment(t *testing.T) {
	srv, engine := newUIServerWithEngine(t)
	_, err := engine.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = engine.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
		BlueGreenDeploymentConfiguration: &codedeploy.BlueGreenDeploymentConfiguration{
			DeploymentReadyOption: &codedeploy.DeploymentReadyOption{ActionOnTimeout: codedeploy.ReadyActionStop},
		},
	})
	require.NoError(t, err)
	d, err := engine.CreateDeployment(codedeploy.DeploymentInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
		Revision: &codedeploy.Revision{RevisionType: "String", String: &codedeploy.StringLocation{Content: "sha=abc"}},
	})
	require.NoError(t, err)
	path := "/apps/shop/groups/prod/deployments/" + d.DeploymentId

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "Waiting for approval")
	assert.Contains(t, rec.Body.String(), "sha=abc")

	req := httptest.NewRequest(http.MethodPost, path+"/approve", nil)
	req.Header.Set("Origin", "http://"+req.Host)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "success=")

	got, err := engine.GetDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentInProgress, got.Status)
}

func TestPagesRender(t *testing.T) {
	srv := newUIServer(t)
	for path, want := range map[string]string{
		"/":            "Applications",
		"/configs":     "Deployment configurations",
		"/credentials": "Credentials",
		"/metrics":     "Metrics",
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), want, path)
	}
}

func TestCreateAppShowsTheMessageNotTheWireCode(t *testing.T) {
	srv := newUIServer(t)
	form := url.Values{"name": {"bad name!"}, "description": {""}}
	req := httptest.NewRequest(http.MethodPost, "/apps", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	require.Equal(t, http.StatusSeeOther, rec.Code)
	flash := rec.Header().Get("Location")
	assert.NotContains(t, flash, "Exception", "the wire code stays out of the flash: %s", flash)
	assert.NotContains(t, flash, "Error", "the wire code stays out of the flash: %s", flash)
}

func TestAppPageRenders(t *testing.T) {
	srv := newUIServer(t)
	// The engine behind this server is empty; the app page renders the error
	// template for a missing application.
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/apps/nope", nil))
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "Application not found")
}

// openUI serves the UI without sign-in (auth.enabled: false) so tests can
// exercise the pages directly; sign-in is covered in pkgs/v1/server/ui.
func openUI[T interface {
	SetAuth(sharedui.Auth) *sharedui.Server
}](s T) T {
	s.SetAuth(sharedui.Auth{Open: true})
	return s
}

// TestTerraformPage checks that the Terraform tab points the provider at this
// server and shows examples/codedeploy/terraform/main.tf.
func TestTerraformPage(t *testing.T) {
	rec := httptest.NewRecorder()
	newUIServer(t).Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/terraform", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `href="/terraform" class="nav-link active"`)
	assert.Contains(t, body, `data-copy="terraform-provider"`)
	assert.Contains(t, body, `codedeploy = &#34;http://localhost:9390&#34;`)
	assert.Contains(t, body, `aws_codedeploy_deployment_group`)
}

// newGatedDeployment creates app "shop", a group "prod" requiring approval
// within 30 minutes and a deployment waiting for approval.
func newGatedDeployment(t *testing.T, engine *codedeploy.Engine) *codedeploy.Deployment {
	t.Helper()
	_, err := engine.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)
	_, err = engine.CreateDeploymentGroup(codedeploy.GroupInput{
		ApplicationName: "shop", DeploymentGroupName: "prod",
		BlueGreenDeploymentConfiguration: &codedeploy.BlueGreenDeploymentConfiguration{
			DeploymentReadyOption: &codedeploy.DeploymentReadyOption{ActionOnTimeout: codedeploy.ReadyActionStop, WaitTimeInMinutes: 30},
		},
	})
	require.NoError(t, err)
	d, err := engine.CreateDeployment(codedeploy.DeploymentInput{
		ApplicationName: "shop", DeploymentGroupName: "prod", Caller: "arn:aws:iam::123456789012:role/ci",
		Description: ptr("release 1.2.3"),
		Revision:    &codedeploy.Revision{RevisionType: "String", String: &codedeploy.StringLocation{Content: "sha=abc123"}},
	})
	require.NoError(t, err)
	return d
}

func ptr(s string) *string { return &s }

func get(t *testing.T, h http.Handler, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func post(t *testing.T, h http.Handler, path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://"+req.Host)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestWaitingForApprovalList(t *testing.T) {
	srv, engine := newUIServerWithEngine(t)
	d := newGatedDeployment(t, engine)
	h := srv.Handler()

	rec := get(t, h, "/")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, "1 waiting for approval", "count in the page header")
	assert.Contains(t, body, `id="waiting-for-approval"`)
	for _, want := range []string{d.DeploymentId, "shop", "prod", "sha=abc123", "release 1.2.3", "arn:aws:iam::123456789012:role/ci"} {
		assert.Contains(t, body, want)
	}
	assert.Regexp(t, `(29m \d\ds|30m 00s)`, body, "time left before the deployment stops")
	approve := "/apps/shop/groups/prod/deployments/" + d.DeploymentId + "/approve"
	reject := "/apps/shop/groups/prod/deployments/" + d.DeploymentId + "/stop"
	assert.Contains(t, body, `action="`+approve+`"`)
	assert.Contains(t, body, `action="`+reject+`"`)
	assert.Contains(t, body, `data-confirm="Reject deployment`)

	for _, path := range []string{"/apps/shop", "/apps/shop/groups/prod"} {
		rec := get(t, h, path)
		require.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), "Waiting for approval", path)
		assert.Contains(t, rec.Body.String(), `action="`+approve+`"`, path)
		assert.Contains(t, rec.Body.String(), `name="return" value="`+path+`"`, path)
	}

	rec = get(t, h, "/apps/shop/groups/prod/deployments/"+d.DeploymentId)
	assert.Contains(t, rec.Body.String(), "Time left before it stops")
	assert.Regexp(t, `(29m \d\ds|30m 00s)`, rec.Body.String())

	// Nothing waiting: no section, no header badge.
	_, err := engine.StopDeployment(d.DeploymentId)
	require.NoError(t, err)
	body = get(t, h, "/").Body.String()
	assert.NotContains(t, body, `id="waiting-for-approval"`)
	assert.NotContains(t, body, "waiting for approval</a>")
}

func TestInlineApproveAndRejectReturnToPage(t *testing.T) {
	srv, engine := newUIServerWithEngine(t)
	d := newGatedDeployment(t, engine)
	h := srv.Handler()

	rec := post(t, h, "/apps/shop/groups/prod/deployments/"+d.DeploymentId+"/approve", url.Values{"return": {"/"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.True(t, strings.HasPrefix(rec.Header().Get("Location"), "/?success="), rec.Header().Get("Location"))
	got, err := engine.GetDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentInProgress, got.Status)
	assert.Equal(t, codedeploy.ApprovalManual, got.ApprovalMode)

	d2, err := engine.CreateDeployment(codedeploy.DeploymentInput{ApplicationName: "shop", DeploymentGroupName: "prod",
		Revision: &codedeploy.Revision{RevisionType: "String", String: &codedeploy.StringLocation{Content: "v2"}}})
	require.NoError(t, err)
	rec = post(t, h, "/apps/shop/groups/prod/deployments/"+d2.DeploymentId+"/stop", url.Values{"return": {"/apps/shop"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.True(t, strings.HasPrefix(rec.Header().Get("Location"), "/apps/shop?success="), rec.Header().Get("Location"))
	got, err = engine.GetDeployment(d2.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentStopped, got.Status)

	// Open redirects are refused: the deployment page is used instead.
	rec = post(t, h, "/apps/shop/groups/prod/deployments/"+d2.DeploymentId+"/stop", url.Values{"return": {"//evil.example"}})
	assert.True(t, strings.HasPrefix(rec.Header().Get("Location"), "/apps/shop/groups/prod/deployments/"+d2.DeploymentId+"?error="))

	// Cross-origin posts are rejected (CSRF protection unchanged).
	req := httptest.NewRequest(http.MethodPost, "/apps/shop/groups/prod/deployments/"+d2.DeploymentId+"/approve", nil)
	req.Header.Set("Origin", "http://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func TestGroupApprovalSettingForms(t *testing.T) {
	srv, engine := newUIServerWithEngine(t)
	h := srv.Handler()
	_, err := engine.CreateApplication(codedeploy.ApplicationInput{ApplicationName: "shop"})
	require.NoError(t, err)

	body := get(t, h, "/apps/shop").Body.String()
	assert.Contains(t, body, `name="approval" value="require"`)
	assert.Contains(t, body, `name="approval" value="auto"`)

	rec := post(t, h, "/apps/shop/groups", url.Values{"name": {"prod"}, "deploymentConfigName": {codedeploy.ConfigAllAtOnce},
		"approval": {"require"}, "waitMinutes": {"45"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "success=")
	g, err := engine.GetDeploymentGroup("shop", "prod")
	require.NoError(t, err)
	require.NotNil(t, g.BlueGreenDeploymentConfiguration)
	assert.Equal(t, codedeploy.DeploymentReadyOption{ActionOnTimeout: codedeploy.ReadyActionStop, WaitTimeInMinutes: 45},
		*g.BlueGreenDeploymentConfiguration.DeploymentReadyOption)
	assert.Contains(t, get(t, h, "/apps/shop/groups/prod").Body.String(), `value="require" checked`)

	rec = post(t, h, "/apps/shop/groups/prod/approval", url.Values{"approval": {"auto"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "success=")
	g, err = engine.GetDeploymentGroup("shop", "prod")
	require.NoError(t, err)
	assert.Equal(t, codedeploy.ReadyActionContinue, g.BlueGreenDeploymentConfiguration.DeploymentReadyOption.ActionOnTimeout)

	rec = post(t, h, "/apps/shop/groups/prod/approval", url.Values{"approval": {"require"}, "waitMinutes": {"9999"}})
	assert.Contains(t, rec.Header().Get("Location"), "error=", "the AWS wait limit applies")

	// The deployment page shows the audit trail.
	d, err := engine.CreateDeployment(codedeploy.DeploymentInput{ApplicationName: "shop", DeploymentGroupName: "prod",
		Revision: &codedeploy.Revision{RevisionType: "String", String: &codedeploy.StringLocation{Content: "v1"}}})
	require.NoError(t, err)
	body = get(t, h, "/apps/shop/groups/prod/deployments/"+d.DeploymentId).Body.String()
	assert.Contains(t, body, `data-approval-mode="auto-group"`)
}

// fakeIAM is an OpenIAM resolver with fixed identities per access key.
type fakeIAM map[string]*iampolicy.Identity

func (f fakeIAM) SigningKey(accessKeyID, _, date, region, service string) ([]byte, *iampolicy.Identity, error) {
	id, ok := f[accessKeyID]
	if !ok {
		return nil, nil, &codedError{}
	}
	return credentials.DeriveSigningKey("secret", date, region, service), id, nil
}

func (f fakeIAM) AuthenticateSecret(accessKeyID, _, _ string) (*iampolicy.Identity, error) {
	_, id, err := f.SigningKey(accessKeyID, "", "", "", "")
	return id, err
}

type codedError struct{}

func (*codedError) Error() string      { return "unknown access key" }
func (*codedError) AWSCode() string    { return "InvalidClientTokenId" }
func (*codedError) AWSMessage() string { return "unknown access key" }
func (*codedError) HTTPStatus() int    { return http.StatusForbidden }

func identityWith(name, policy string) *iampolicy.Identity {
	return &iampolicy.Identity{
		Type: iampolicy.TypeUser, ARN: "arn:aws:iam::123456789012:user/" + name, Account: "123456789012",
		UserName: name, AccessKeyID: "AKIA" + strings.ToUpper(name), Policies: []string{policy},
	}
}

// TestDecisionsRespectIAM signs in to the UI with OpenIAM identities and
// checks that approving, rejecting and auto-approving are authorized like the
// API actions.
func TestDecisionsRespectIAM(t *testing.T) {
	const groupARN = "arn:aws:codedeploy:us-east-1:123456789012:application:shop:deploymentgroup:prod"
	approver := identityWith("approver", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"codedeploy:*","Resource":"*"}]}`)
	deployer := identityWith("deployer", `{"Version":"2012-10-17","Statement":[
		{"Effect":"Allow","Action":"codedeploy:*","Resource":"*"},
		{"Effect":"Deny","Action":["codedeploy:ContinueDeployment","codedeploy:StopDeployment"],"Resource":"`+groupARN+`"}]}`)
	resolver := fakeIAM{approver.AccessKeyID: approver, deployer.AccessKeyID: deployer}
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	iamSrv := httptest.NewServer(iamauth.NewHandler("tok", resolver, log))
	t.Cleanup(iamSrv.Close)
	enf := iamauth.Setup(iamauth.Options{Token: "tok", Config: iamauth.Config{URL: iamSrv.URL, CacheSeconds: -1},
		Service: "codedeploy", Account: "123456789012",
		Map: func(*http.Request, []byte) (*iamauth.Target, error) { return nil, nil }})

	engine, err := codedeploy.New(memory.New(), codedeploy.Options{Region: "us-east-1", AccountID: "123456789012"})
	require.NoError(t, err)
	srv := ui.NewServer(0, engine, credentials.NewMemoryCredentialStore(), "http://localhost:9390",
		"us-east-1", "123456789012", true, enf, log)
	srv.SetAuth(sharedui.Auth{Service: "codedeploy", Title: "OpenCodeDeploy", IAMManaged: true,
		Authenticate: func(_ context.Context, _ *http.Request, accessKeyID, _ string) (sharedui.Principal, error) {
			id, ok := resolver[accessKeyID]
			if !ok {
				return sharedui.Principal{}, sharedui.ErrInvalidLogin
			}
			return sharedui.Principal{Name: id.ARN, Identity: id}, nil
		}})
	h := srv.Handler()
	login := func(id *iampolicy.Identity) *http.Cookie {
		rec := post(t, h, "/login", url.Values{"accessKeyId": {id.AccessKeyID}, "secretAccessKey": {"secret"}, "next": {"/"}})
		require.Equal(t, http.StatusSeeOther, rec.Code)
		cookies := rec.Result().Cookies()
		require.NotEmpty(t, cookies)
		return cookies[0]
	}
	d := newGatedDeployment(t, engine)
	deployPath := "/apps/shop/groups/prod/deployments/" + d.DeploymentId

	// The deployer may not approve or reject.
	asDeployer := login(deployer)
	for _, action := range []string{"/approve", "/stop"} {
		rec := post(t, h, deployPath+action, url.Values{"return": {"/"}}, asDeployer)
		require.Equal(t, http.StatusSeeOther, rec.Code)
		loc := rec.Header().Get("Location")
		assert.True(t, strings.HasPrefix(loc, "/?error="), loc)
		assert.Contains(t, loc, "is+not+authorized+to+perform", "the flash says what was refused, in words: "+loc)
		assert.NotContains(t, loc, "AccessDenied", "the wire code stays out of the flash: "+loc)
	}
	got, err := engine.GetDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentReady, got.Status, "denied decisions change nothing")

	// Nor auto-approve a deployment from the console.
	rec := post(t, h, "/apps/shop/groups/prod/deployments", url.Values{"bundle": {"v2"}, "autoApprove": {"true"}}, asDeployer)
	assert.Contains(t, rec.Header().Get("Location"), "error=")
	waiting, err := engine.ListDeploymentsAwaitingApproval()
	require.NoError(t, err)
	assert.Len(t, waiting, 1, "no deployment was created")
	// Without auto-approve the deployer still creates (gated) deployments.
	rec = post(t, h, "/apps/shop/groups/prod/deployments", url.Values{"bundle": {"v2"}}, asDeployer)
	assert.Contains(t, rec.Header().Get("Location"), "success=")

	// The approver may, and is recorded as approver.
	asApprover := login(approver)
	rec = post(t, h, deployPath+"/approve", url.Values{"return": {"/apps/shop/groups/prod"}}, asApprover)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.True(t, strings.HasPrefix(rec.Header().Get("Location"), "/apps/shop/groups/prod?success="), rec.Header().Get("Location"))
	got, err = engine.GetDeployment(d.DeploymentId)
	require.NoError(t, err)
	assert.Equal(t, codedeploy.DeploymentInProgress, got.Status)
	assert.Equal(t, approver.ARN, got.ApprovedBy)
	assert.Equal(t, codedeploy.ApprovalManual, got.ApprovalMode)
	body := get(t, h, deployPath, asApprover).Body.String()
	assert.Contains(t, body, approver.ARN)
	assert.Contains(t, body, "Approved manually")

	rec = post(t, h, "/apps/shop/groups/prod/deployments", url.Values{"bundle": {"v3"}, "autoApprove": {"true"}}, asApprover)
	assert.Contains(t, rec.Header().Get("Location"), "success=")
	all, err := engine.ListDeployments("shop", "prod", []string{codedeploy.DeploymentInProgress})
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, codedeploy.ApprovalAutoDeployment, all[0].ApprovalMode)
	assert.Equal(t, approver.ARN, all[0].CreatedBy)
}
