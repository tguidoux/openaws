package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/config"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
	"github.com/tguidoux/openaws/pkgs/v1/server/console"
)

const testToken = "test-openaws-token"

func testLog() logger.LoggerInterface {
	return logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
}

// fakeService is a service with a real admin API and a small HTML UI written
// for "/" (like the real service UIs).
type fakeService struct {
	name  string
	store credentials.CredentialStore
	api   *httptest.Server
	ui    *httptest.Server
	seen  chan *http.Request
}

func newFakeService(t *testing.T, name string) *fakeService {
	t.Helper()
	f := &fakeService{name: name, store: credentials.NewMemoryCredentialStore(), seen: make(chan *http.Request, 10)}
	h := admin.New(admin.Config{Token: testToken}, admin.Info{Service: name, Region: "us-east-1"}, f.store, testLog())
	f.api = httptest.NewServer(h.Wrap(http.NotFoundHandler()))
	t.Cleanup(f.api.Close)
	f.ui = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case f.seen <- r.Clone(context.Background()):
		default:
		}
		switch {
		case r.URL.Path == "/" && r.Method == http.MethodGet:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, `<html><head><title>`+name+`</title><link href="/static/style.css"></head><body>`+
				`<a href="/queues/new">New</a><form action="/queues/create" method="POST"></form>`+
				`<a href="//cdn.example.com/x.js">cdn</a><a href="https://aws.amazon.com/">aws</a></body></html>`)
		case r.URL.Path == "/queues/create" && r.Method == http.MethodPost:
			http.Redirect(w, r, "/queues/demo?success=created", http.StatusSeeOther)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.ui.Close)
	return f
}

func (f *fakeService) register(t *testing.T, consoleURL string) {
	t.Helper()
	r := console.NewRegistrar(console.Config{URL: consoleURL, Token: testToken}, console.Registration{
		Name: f.name, Title: "Open" + strings.ToUpper(f.name), APIURL: f.api.URL, UIURL: f.ui.URL, AdminAPI: true, Region: "us-east-1",
	}, testLog())
	require.NoError(t, r.Heartbeat(context.Background()))
}

type harness struct {
	app    *app
	srv    *httptest.Server
	client *http.Client
}

func newHarness(t *testing.T, mutate func(*ServerConfig)) *harness {
	t.Helper()
	cfg := ServerConfig{
		Server:  ServerHTTPConfig{Port: 1},
		OpenAWS: console.Integration{Token: testToken},
		Console: ConsoleConfig{DisplayName: "openaws", Region: "us-east-1", AccountID: "123456789012",
			StatePath: filepath.Join(t.TempDir(), "state.json")},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	state, err := loadState(cfg.Console.StatePath, settings{DisplayName: cfg.Console.DisplayName})
	if cfg.Console.StatePath == "" {
		cfg.Console.StatePath = filepath.Join(t.TempDir(), "state.json")
	}
	require.NoError(t, err)
	a := newApp(cfg, state, testLog())
	srv := httptest.NewServer(a.routes())
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &harness{app: a, srv: srv, client: client}
}

// post submits a same-origin form, like a browser.
func (h *harness) post(t *testing.T, path string, form url.Values) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", h.srv.URL)
	resp, err := h.client.Do(req)
	require.NoError(t, err)
	return resp
}

func (h *harness) get(t *testing.T, path string) (*http.Response, string) {
	t.Helper()
	resp, err := h.client.Get(h.srv.URL + path)
	require.NoError(t, err)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestRegistrationRequiresToken(t *testing.T) {
	h := newHarness(t, nil)
	body, _ := json.Marshal(console.Registration{Name: "sqs", APIURL: "http://x"})
	resp, err := http.Post(h.srv.URL+console.RegisterPath, "application/json", bytes.NewReader(body))
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Empty(t, h.app.registry.list())
}

func TestOnlyRegisteredServicesAreShownAndExpire(t *testing.T) {
	h := newHarness(t, nil)
	sqs := newFakeService(t, "sqs")
	sqs.register(t, h.srv.URL)

	services := h.app.views()
	require.Len(t, services, 1)
	assert.Equal(t, "sqs", services[0].Name)

	// No heartbeat for longer than the TTL: the service disappears.
	h.app.registry.now = func() time.Time { return time.Now().Add(time.Hour) }
	assert.Empty(t, h.app.views())
}

func TestOnboardingCreatesSharedKeyOnEveryService(t *testing.T) {
	h := newHarness(t, nil)
	sqs, ssm := newFakeService(t, "sqs"), newFakeService(t, "ssm")
	sqs.register(t, h.srv.URL)
	ssm.register(t, h.srv.URL)

	// Every page redirects to onboarding until it is done.
	resp, _ := h.get(t, "/")
	assert.Equal(t, "/onboarding", resp.Header.Get("Location"))

	resp = h.post(t, "/onboarding", url.Values{
		"password": {"correct horse battery"}, "passwordConfirm": {"correct horse battery"},
		"createKey": {"1"}, "keyLabel": {"first"}, "displayName": {"Acme Cloud"}, "region": {"eu-west-3"},
	})
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.Contains(t, string(body), "Access key created")

	sqsKeys, _ := sqs.store.List()
	ssmKeys, _ := ssm.store.List()
	require.Len(t, sqsKeys, 1)
	require.Len(t, ssmKeys, 1)
	assert.Equal(t, sqsKeys[0].AccessKeyID, ssmKeys[0].AccessKeyID, "one key works on every service")
	assert.Equal(t, "us-east-1", sqsKeys[0].Region, "keys use the service region (SigV4 scope), not the console default")
	assert.Contains(t, string(body), "AWS_DEFAULT_REGION=us-east-1")
	assert.Contains(t, string(body), sqsKeys[0].AccessKeyID)

	// The secret was shown once; the console does not persist it.
	full, err := sqs.store.GetByAccessKeyID(sqsKeys[0].AccessKeyID)
	require.NoError(t, err)
	assert.Contains(t, string(body), full.SecretAccessKey)
	st := h.app.state.snapshot()
	assert.True(t, st.Onboarded)
	assert.Equal(t, "Acme Cloud", st.Settings.DisplayName)
	raw, _ := json.Marshal(st)
	assert.NotContains(t, string(raw), full.SecretAccessKey)
	assert.NotContains(t, string(raw), "correct horse battery")

	// Onboarding cannot run twice.
	resp = h.post(t, "/onboarding", url.Values{"password": {"another password!!"}})
	resp.Body.Close()
	assert.Equal(t, "/", resp.Header.Get("Location"))
}

func TestOnboardingRejectsShortPassword(t *testing.T) {
	h := newHarness(t, nil)
	resp := h.post(t, "/onboarding", url.Values{"password": {"short"}, "passwordConfirm": {"short"}})
	resp.Body.Close()
	assert.Contains(t, resp.Header.Get("Location"), "error=")
	assert.False(t, h.app.state.snapshot().Onboarded)
}

func TestLoginGatesPagesAfterOnboarding(t *testing.T) {
	h := newHarness(t, nil)
	_, err := h.app.onboard(context.Background(), onboardingRequest{Password: "correct horse battery"})
	require.NoError(t, err)

	resp, _ := h.get(t, "/access-keys")
	assert.Equal(t, http.StatusSeeOther, resp.StatusCode)
	assert.True(t, strings.HasPrefix(resp.Header.Get("Location"), "/login"))

	resp = h.post(t, "/login", url.Values{"password": {"wrong password"}, "next": {"/access-keys"}})
	resp.Body.Close()
	assert.Contains(t, resp.Header.Get("Location"), "error=")

	resp = h.post(t, "/login", url.Values{"password": {"correct horse battery"}, "next": {"//evil.example.com"}})
	resp.Body.Close()
	assert.Equal(t, "/", resp.Header.Get("Location"), "open redirects are refused")

	resp, body := h.get(t, "/")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, "No service is connected yet")
}

func TestLoginCanBeDisabled(t *testing.T) {
	off := false
	h := newHarness(t, func(c *ServerConfig) { c.Console.Login = &off })
	_, err := h.app.onboard(context.Background(), onboardingRequest{})
	require.NoError(t, err)
	resp, _ := h.get(t, "/")
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestServiceUIIsProxiedWithRewrittenLinks(t *testing.T) {
	off := false
	h := newHarness(t, func(c *ServerConfig) { c.Console.Login = &off })
	sqs := newFakeService(t, "sqs")
	sqs.register(t, h.srv.URL)
	_, err := h.app.onboard(context.Background(), onboardingRequest{})
	require.NoError(t, err)

	resp, body := h.get(t, "/services/sqs/")
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	assert.Contains(t, body, `href="/services/sqs/queues/new"`)
	assert.Contains(t, body, `action="/services/sqs/queues/create"`)
	assert.Contains(t, body, `href="/services/sqs/static/style.css"`)
	assert.Contains(t, body, `href="//cdn.example.com/x.js"`, "protocol-relative URLs are untouched")
	assert.Contains(t, body, `href="https://aws.amazon.com/"`, "absolute URLs are untouched")
	assert.Contains(t, body, `<meta name="openaws-base-path" content="/services/sqs">`)
	assert.Contains(t, body, `openaws-console-bar`, "the console bar is injected")
	assert.Contains(t, body, `<a class="oa-side-item active" href="/services/sqs/"`, "the console sidebar lists the service as active")
	assert.Contains(t, body, `data-theme-toggle`, "the console bar carries the shared theme toggle")

	// Form posts are forwarded with the service origin (the service UI's CSRF
	// check compares Origin with its own host) and redirects stay under the prefix.
	resp = h.post(t, "/services/sqs/queues/create", url.Values{"name": {"demo"}})
	resp.Body.Close()
	assert.Equal(t, http.StatusSeeOther, resp.StatusCode)
	assert.Equal(t, "/services/sqs/queues/demo?success=created", resp.Header.Get("Location"))
	var posted *http.Request
	for r := range sqs.seen {
		if r.Method == http.MethodPost {
			posted = r
			break
		}
	}
	require.NotNil(t, posted)
	assert.Equal(t, sqs.ui.URL, posted.Header.Get("Origin"))
	assert.Empty(t, posted.Header.Get("Cookie"), "the console session never reaches services")

	// Unknown services are not proxied.
	resp, _ = h.get(t, "/services/ssm/")
	assert.Equal(t, http.StatusSeeOther, resp.StatusCode)
}

func TestCrossOriginPostsAreRejected(t *testing.T) {
	h := newHarness(t, nil)
	req, _ := http.NewRequest(http.MethodPost, h.srv.URL+"/onboarding", strings.NewReader("password=xxxxxxxxxxxxxxxx"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://evil.example.com")
	resp, err := h.client.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.False(t, h.app.state.snapshot().Onboarded)
}

func TestOnboardingAPIAndServicesAPI(t *testing.T) {
	h := newHarness(t, nil)
	sqs := newFakeService(t, "sqs")
	sqs.register(t, h.srv.URL)

	call := func(method, path, token string, body any) (*http.Response, []byte) {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, h.srv.URL+path, rd)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, b
	}

	resp, _ := call(http.MethodGet, "/api/v1/services", "", nil)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)

	resp, b := call(http.MethodGet, "/api/v1/services", testToken, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var views []serviceView
	require.NoError(t, json.Unmarshal(b, &views))
	require.Len(t, views, 1)
	assert.Equal(t, sqs.api.URL, views[0].Endpoint, "endpoint defaults to the API URL")

	resp, b = call(http.MethodPost, "/api/v1/onboarding", testToken, onboardingRequest{Password: "correct horse battery", CreateKey: true})
	require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
	var res onboardingResult
	require.NoError(t, json.Unmarshal(b, &res))
	require.NotNil(t, res.Credential)
	assert.NotEmpty(t, res.Credential.SecretAccessKey)
	require.Len(t, res.Services, 1)
	assert.True(t, res.Services[0].OK)

	resp, _ = call(http.MethodPost, "/api/v1/onboarding", testToken, onboardingRequest{Password: "correct horse battery"})
	assert.Equal(t, http.StatusConflict, resp.StatusCode)
}

func TestStatePersistsAcrossRestarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := loadState(path, settings{})
	require.NoError(t, err)
	require.NoError(t, s.onboard("correct horse battery", settings{DisplayName: "Acme"}, "AKIA1"))

	again, err := loadState(path, settings{})
	require.NoError(t, err)
	assert.True(t, again.snapshot().Onboarded)
	assert.Equal(t, "Acme", again.snapshot().Settings.DisplayName)
	assert.True(t, again.checkPassword("correct horse battery"))
	assert.False(t, again.checkPassword("wrong"))
}

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"/access-keys":        "/access-keys",
		"/services/sqs/?a=b":  "/services/sqs/?a=b",
		"":                    "/",
		"//evil.com":          "/",
		"/\t/evil.com":        "/",
		"/\n/evil.com":        "/",
		"/\\evil.com":         "/",
		"https://evil.com/x":  "/",
		"javascript:alert(1)": "/",
		"relative":            "/",
		"/%2F%2Fevil.com":     "/",
	} {
		assert.Equal(t, want, safeNext(in), "input %q", in)
	}
}

func TestEnablingLoginAfterOnboardingAsksForPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	off := false
	h := newHarness(t, func(c *ServerConfig) { c.Console.Login = &off; c.Console.StatePath = path })
	_, err := h.app.onboard(context.Background(), onboardingRequest{})
	require.NoError(t, err)

	// Restart with login enabled: the console must offer to set a password
	// instead of locking everyone out.
	h2 := newHarness(t, func(c *ServerConfig) { c.Console.StatePath = path })
	resp, _ := h2.get(t, "/")
	assert.Equal(t, "/onboarding", resp.Header.Get("Location"))
	_, body := h2.get(t, "/onboarding")
	assert.Contains(t, body, "Set the console password")

	resp = h2.post(t, "/onboarding", url.Values{"password": {"new console password"}, "passwordConfirm": {"new console password"}})
	resp.Body.Close()
	assert.Equal(t, http.StatusSeeOther, resp.StatusCode)
	resp, _ = h2.get(t, "/")
	assert.Equal(t, http.StatusOK, resp.StatusCode, "logged in after setting the password")
	assert.True(t, h2.app.state.checkPassword("new console password"))

	// It cannot be used to overwrite an existing password.
	assert.Error(t, h2.app.state.setPassword("another password!!"))
}

func TestSharedServiceEnvironmentIsAccepted(t *testing.T) {
	var cfg ServerConfig
	err := config.ApplyEnvOverrides(&cfg, []string{
		"OPENAWS__TOKEN=tok", "OPENAWS__CONSOLE__URL=http://localhost:9320",
	})
	require.NoError(t, err, "one shell/compose env for console and services must not crash the console")
	assert.Equal(t, "tok", cfg.OpenAWS.Token)
}

func TestAccessKeysListsEachKeyOnceWithItsServices(t *testing.T) {
	off := false
	h := newHarness(t, func(c *ServerConfig) { c.Console.Login = &off })
	sqs, ssm := newFakeService(t, "sqs"), newFakeService(t, "ssm")
	sqs.register(t, h.srv.URL)
	ssm.register(t, h.srv.URL)
	res, err := h.app.onboard(context.Background(), onboardingRequest{CreateKey: true, KeyLabel: "shared"})
	require.NoError(t, err)
	id := res.Credential.AccessKeyID
	_, err = sqs.store.Create("sqs-only", "us-east-1", "123456789012")
	require.NoError(t, err)

	resp, body := h.get(t, "/access-keys")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, 1, strings.Count(body, id), "a key held by every service is listed once")
	assert.Contains(t, body, "All services")
	assert.Contains(t, body, "(1 of 2)", "a key missing from some services shows its coverage")
}

func TestGroupKeysCollectsServicesAndErrors(t *testing.T) {
	older := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := older.Add(time.Hour)
	keys, errs := groupKeys([]serviceKeys{
		{Title: "OpenSQS", Keys: []admin.Credential{{AccessKeyID: "A", CreatedAt: older}, {AccessKeyID: "B", CreatedAt: newer}}},
		{Title: "OpenSSM", Keys: []admin.Credential{{AccessKeyID: "A", CreatedAt: newer}}},
		{Title: "OpenIAM", Error: "admin API disabled on this service"},
	})
	require.Len(t, keys, 2)
	assert.Equal(t, "B", keys[0].AccessKeyID, "newest first, using the earliest creation of each key")
	assert.Equal(t, []string{"OpenSQS", "OpenSSM"}, keys[1].Services)
	assert.Equal(t, older, keys[1].CreatedAt)
	require.Len(t, errs, 1)
	assert.Equal(t, "OpenIAM", errs[0].Title)
}

func TestRewriteHTMLPutsTheBarInTheSidebarSlot(t *testing.T) {
	page := []byte(`<html><head></head><body class="oa-app"><aside class="oa-side" data-oa-bar-slot><nav>svc</nav></aside></body></html>`)
	out := string(rewriteHTML(page, "/services/x", "<BAR>"))
	assert.Contains(t, out, `data-oa-bar-slot><BAR><nav>svc</nav>`)

	plain := string(rewriteHTML([]byte(`<html><head></head><body><p>x</p></body></html>`), "/services/x", "<BAR>"))
	assert.Contains(t, plain, `<body><BAR><p>x</p>`)
}

func TestCredentialsOfIAMManagedServicesRedirectToOpenIAM(t *testing.T) {
	off := false
	h := newHarness(t, func(c *ServerConfig) { c.Console.Login = &off })
	sqs := newFakeService(t, "sqs")
	iam := newFakeService(t, "iam")
	for _, f := range []*fakeService{sqs, iam} {
		managed := f.name == "sqs"
		r := console.NewRegistrar(console.Config{URL: h.srv.URL, Token: testToken}, console.Registration{
			Name: f.name, Title: "Open" + strings.ToUpper(f.name), APIURL: f.api.URL, UIURL: f.ui.URL, AdminAPI: true, IAMManaged: managed,
		}, testLog())
		require.NoError(t, r.Heartbeat(context.Background()))
	}
	_, err := h.app.onboard(context.Background(), onboardingRequest{})
	require.NoError(t, err)

	resp, _ := h.get(t, "/services/sqs/credentials")
	assert.Equal(t, http.StatusSeeOther, resp.StatusCode)
	assert.Equal(t, "/services/iam/credentials?from=sqs", resp.Header.Get("Location"))

	resp, _ = h.get(t, "/services/iam/credentials")
	assert.NotEqual(t, http.StatusSeeOther, resp.StatusCode, "OpenIAM's own Credentials page is proxied")
}

func TestCLISetupListsAnEndpointPerAWSService(t *testing.T) {
	c := buildCLISetup([]serviceView{
		{Name: "sqs", Title: "OpenSQS", Endpoint: "http://sqs-api.example", IAMManaged: true},
		{Name: "iam", Title: "OpenIAM", Endpoint: "http://iam-api.example"},
		{Name: "flags", Title: "OpenFlags", Endpoint: "http://flags-api.example"},
		{Name: "tickets", Title: "OpenTickets", Endpoint: "http://tickets-api.example"},
	}, "dev", "eu-west-1", "AKIAEXAMPLE000001")

	var ids []string
	for _, e := range c.Endpoints {
		ids = append(ids, e.ServiceID)
	}
	assert.Equal(t, []string{"appconfig", "appconfigdata", "iam", "sqs", "sts"}, ids)
	assert.Equal(t, []string{"OpenTickets"}, c.Skipped, "services without an AWS SDK counterpart are listed apart")
	assert.True(t, c.IAMManaged)

	assert.Contains(t, c.ConfigFile, "[profile dev]\nregion = eu-west-1\nservices = dev-services\n")
	assert.Contains(t, c.ConfigFile, "[services dev-services]\n")
	assert.Contains(t, c.ConfigFile, "sts =\n  endpoint_url = http://iam-api.example\n")
	assert.Contains(t, c.ConfigFile, "aws_access_key_id = AKIAEXAMPLE000001")
	assert.Contains(t, c.ConfigCommands, "aws configure set services dev-services --profile dev")
	assert.Contains(t, c.ConfigCommands, "sqs =\n  endpoint_url = http://sqs-api.example\n")
	assert.Contains(t, c.EnvVars, "export AWS_ENDPOINT_URL_SQS=http://sqs-api.example")
	assert.NotContains(t, c.ConfigFile+c.ConfigCommands+c.EnvVars, "tickets-api", "no endpoint for tickets")
}

func TestCLISetupPageRendersAndValidatesInput(t *testing.T) {
	off := false
	h := newHarness(t, func(c *ServerConfig) { c.Console.Login = &off })
	newFakeService(t, "sqs").register(t, h.srv.URL)
	_, err := h.app.onboard(context.Background(), onboardingRequest{})
	require.NoError(t, err)

	resp, body := h.get(t, "/cli-setup?profile=work&accessKeyId=AKIAEXAMPLE000001")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, "[profile work]")
	assert.Contains(t, body, "AWS_ENDPOINT_URL_SQS=")
	assert.Contains(t, body, "aws_access_key_id = AKIAEXAMPLE000001")

	_, body = h.get(t, "/cli-setup?profile=bad%0Aname&accessKeyId=not-a-key")
	assert.Contains(t, body, "[profile openaws]", "an invalid profile name falls back to the default")
	assert.NotContains(t, body, "bad\nname")
	assert.NotContains(t, body, "not-a-key")
}

func TestLLMDocIsPublicBeforeOnboarding(t *testing.T) {
	h := newHarness(t, nil)
	for _, path := range []string{"/llm.txt", "/llms.txt"} {
		resp, body := h.get(t, path)
		assert.Equal(t, http.StatusOK, resp.StatusCode, path)
		assert.Equal(t, "text/plain; charset=utf-8", resp.Header.Get("Content-Type"))
		assert.Contains(t, body, "/api/v1/services")
	}
}
