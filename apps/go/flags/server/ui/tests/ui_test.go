package tests

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/apps/go/flags/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/flags"
	"github.com/tguidoux/openaws/pkgs/v1/flags/schema"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

type fixture struct {
	srv          http.Handler
	engine       *flags.Engine
	app, env, pr string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine, err := flags.New(memory.New(), flags.Options{Region: "us-east-1", AccountID: "123456789012", Secret: []byte("s")})
	require.NoError(t, err)
	ctx := context.Background()
	app, err := engine.CreateApplication(ctx, "shop", "", nil)
	require.NoError(t, err)
	env, err := engine.CreateEnvironment(ctx, app.Id, "prod", "", nil, nil)
	require.NoError(t, err)
	p, err := engine.CreateConfigurationProfile(ctx, app.Id, flags.CreateProfileInput{Name: "flags", LocationUri: "hosted", Type: schema.ProfileTypeFeatureFlags})
	require.NoError(t, err)
	_, err = engine.PutFlag(ctx, app.Id, p.Id, "checkout", schema.FlagDefinition{Name: "Checkout"}, nil)
	require.NoError(t, err)
	srv := openUI(ui.NewServer(0, engine, credentials.NewMemoryCredentialStore(), "http://localhost:9370", "us-east-1", "123456789012", true, log))
	return &fixture{srv: srv.Handler(), engine: engine, app: app.Id, env: env.Id, pr: p.Id}
}

func (f *fixture) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func (f *fixture) post(t *testing.T, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)
	return rec
}

func TestPagesRender(t *testing.T) {
	f := newFixture(t)
	profile := "/apps/" + f.app + "/profiles/" + f.pr
	for path, want := range map[string]string{
		"/":                         "shop",
		"/apps/" + f.app:            "Configuration profiles",
		profile:                     "checkout",
		profile + "/flags/checkout": "Targeting rules",
		profile + "/versions":       "Versions of flags",
		"/apps/" + f.app + "/environments/" + f.env: "Deployments",
		"/apps/" + f.app + "/sdkkeys":               "SDK keys",
		"/strategies":                               "AppConfig.AllAtOnce",
		"/audit":                                    "CreateApplication",
		"/credentials":                              "Credentials",
		"/metrics":                                  "Metrics",
	} {
		rec := f.get(t, path)
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), want, path)
	}
	assert.Equal(t, http.StatusNotFound, f.get(t, "/apps/missing").Code)
}

func TestToggleAndDeployFromUI(t *testing.T) {
	f := newFixture(t)
	path := "/apps/" + f.app + "/profiles/" + f.pr + "/flags/checkout/toggle"
	rec := f.post(t, path, url.Values{"enabled": {"true"}, "env": {f.env}, "deploy": {"true"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "deployed")

	res, err := f.engine.Evaluate(flags.EvaluationRequest{Application: f.app, Environment: f.env, Profile: f.pr})
	require.NoError(t, err)
	assert.True(t, res.Flags["checkout"].Enabled)

	events, _ := f.engine.ListAudit(flags.AuditFilter{Limit: 1})
	assert.Equal(t, "ui", events[0].Actor)
}

func TestAddRuleWithConditionBuilder(t *testing.T) {
	f := newFixture(t)
	base := "/apps/" + f.app + "/profiles/" + f.pr + "/flags/checkout"
	rec := f.post(t, base+"/rules", url.Values{
		"type": {"rollout"}, "id": {"ramp"}, "percentage": {"25"},
		"attr": {"country", "age", ""}, "op": {"$in", "$gte", "$eq"}, "val": {"FR, DE", "18", ""},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.NotContains(t, rec.Header().Get("Location"), "error", rec.Header().Get("Location"))

	doc, err := f.engine.GetFlagDocument(f.app, f.pr)
	require.NoError(t, err)
	rules := doc.Document.Flags["checkout"].OpenFlags.Rules
	require.Len(t, rules, 1)
	assert.Equal(t, "rollout", rules[0].Type)
	assert.InDelta(t, 0.25, *rules[0].Coverage, 1e-9)
	assert.Equal(t, map[string]any{"$in": []any{"FR", "DE"}}, rules[0].Condition["country"])
	assert.Equal(t, map[string]any{"$gte": 18.0}, rules[0].Condition["age"])

	rec = f.post(t, base+"/rules/0/delete", url.Values{})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	doc, _ = f.engine.GetFlagDocument(f.app, f.pr)
	assert.Empty(t, doc.Document.Flags["checkout"].OpenFlags.Rules)
}

func TestEvaluatePanel(t *testing.T) {
	f := newFixture(t)
	rec := f.post(t, "/apps/"+f.app+"/profiles/"+f.pr+"/flags/checkout/evaluate",
		url.Values{"attributes": {`{"id":"u1"}`}, "env": {f.env}, "source": {"latest"}})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "defaultValue")

	rec = f.post(t, "/apps/"+f.app+"/profiles/"+f.pr+"/flags/checkout/evaluate",
		url.Values{"attributes": {`{bad`}, "env": {f.env}})
	assert.Contains(t, rec.Body.String(), "not valid JSON")
}

func TestCreateSDKKeyShowsKeyOnce(t *testing.T) {
	f := newFixture(t)
	rec := f.post(t, "/apps/"+f.app+"/sdkkeys", url.Values{"env": {f.env}, "profile": {f.pr}})
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "sdk-")
	assert.Contains(t, rec.Body.String(), "/openflags/v1/sdk/")
}

// TestLinksAreProxyCompatible checks that every link and form uses a
// root-relative (or page-relative) URL, which the openaws console proxy
// rewrites under /services/flags/. Absolute URLs to the UI host would escape
// the console.
func TestLinksAreProxyCompatible(t *testing.T) {
	f := newFixture(t)
	profile := "/apps/" + f.app + "/profiles/" + f.pr
	attr := regexp.MustCompile(`(?:href|action|src)\s*=\s*"([^"]*)"`)
	for _, path := range []string{"/", "/apps/" + f.app, profile, profile + "/flags/checkout", profile + "/versions",
		"/apps/" + f.app + "/environments/" + f.env, "/apps/" + f.app + "/sdkkeys", "/strategies", "/audit"} {
		body := f.get(t, path).Body.String()
		for _, m := range attr.FindAllStringSubmatch(body, -1) {
			u := m[1]
			ok := strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") || strings.HasPrefix(u, "?") || strings.HasPrefix(u, "#")
			assert.True(t, ok, "%s: %q is not proxy-compatible", path, u)
		}
	}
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
// server and shows examples/flags/terraform/main.tf.
func TestTerraformPage(t *testing.T) {
	rec := newFixture(t).get(t, "/terraform")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `href="/terraform" class="nav-link active"`)
	assert.Contains(t, body, `data-copy="terraform-provider"`)
	assert.Contains(t, body, `appconfig = &#34;http://localhost:9370&#34;`)
	assert.Contains(t, body, `aws_appconfig_deployment`)
}
