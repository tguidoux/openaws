package tests

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/codedeploy/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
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
		"us-east-1", "123456789012", true, log)), engine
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
