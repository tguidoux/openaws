package tests

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

func renderLayout(t *testing.T, p *ui.Page) string {
	t.Helper()
	pages := ui.ParsePages(map[string]string{"p.html": `{{define "content"}}<p>hello</p>{{end}}`}, nil)
	var b strings.Builder
	require.NoError(t, pages["p.html"].ExecuteTemplate(&b, "layout", p))
	return b.String()
}

var thingsBase = ui.Base{ServiceName: "OpenX", NavLinks: []ui.NavLink{{Key: "home", Href: "/", Text: "Things"}}}

func TestRefreshControlInThePanelHeader(t *testing.T) {
	out := renderLayout(t, &ui.Page{Base: thingsBase, Title: "Things", Nav: "home"})
	head := out[strings.Index(out, `class="oa-panel-head"`):strings.Index(out, `class="container"`)]
	assert.Contains(t, head, `data-oa-refresh`, "the control sits in the panel header")
	assert.Contains(t, head, `data-service="OpenX"`, "the interval is remembered per service")
	assert.Contains(t, head, `data-default="0"`, "auto-refresh is off by default")
	assert.Contains(t, head, `aria-label="Refresh now"`)
	assert.Contains(t, head, `aria-label="Auto-refresh interval"`)
	assert.Contains(t, head, `aria-live="polite"`, "Last updated is announced")
	for _, opt := range []string{`value="0">Off`, `value="5">5s`, `value="10">10s`, `value="30">30s`, `value="60">1m`} {
		assert.Contains(t, head, opt)
	}
	assert.NotContains(t, out, `http-equiv="refresh"`, "pages never reload themselves")
	assert.NotContains(t, out, `refresh-toggle`, "the side-bar toggle is gone")
	assert.Less(t, strings.Index(out, `class="oa-page"`), strings.Index(out, `<p>hello</p>`), "the content the control swaps")
}

func TestRefreshControlServiceDefaultAndLivePages(t *testing.T) {
	base := thingsBase
	base.DefaultRefresh = 5
	out := renderLayout(t, &ui.Page{Base: base, Title: "Things", Refresh: 10})
	assert.Contains(t, out, `data-default="5"`)
	assert.Contains(t, out, `data-page="10"`, "a live page asks for its own interval")
}

func TestRefreshControlOptOut(t *testing.T) {
	cases := map[string]*ui.Page{
		"static page":         {Base: thingsBase, Title: "Terraform", HideRefreshControl: true},
		"re-rendered form":    {Base: thingsBase, Title: "Create thing", Form: map[string]string{"name": "x"}},
		"page before sign-in": {Base: ui.Base{ServiceName: "OpenX", HideBuiltinLinks: true}, Title: "Sign in"},
	}
	for name, p := range cases {
		assert.False(t, p.ShowRefreshControl(), name)
		assert.NotContains(t, renderLayout(t, p), `data-oa-refresh`, name)
	}
}

func TestTerraformPageHasNoRefreshControl(t *testing.T) {
	body := renderTerraform(t, ui.TerraformOptions{Service: "ssm", EndpointURL: "http://ssm.internal:9330", Region: "us-east-1", Example: exampleTF})
	assert.NotContains(t, body, `data-oa-refresh`)
}

func TestCredentialsPageHidesRefreshWhileShowingASecret(t *testing.T) {
	var got []*ui.CredentialsPage
	mux := http.NewServeMux()
	ui.NewCredentialHandler(credentials.NewMemoryCredentialStore(), logger.New("test", logger.UncontextualLoggerType, slog.LevelError), "http://api", "us-east-1", "123456789012",
		func(w http.ResponseWriter, p *ui.CredentialsPage) { got = append(got, p) }).RegisterRoutes(mux)
	h := ui.NewServer(0, mux, nil).SetAuth(ui.Auth{Open: true}).Handler()

	do(h, http.MethodGet, "/credentials", nil, nil)
	require.Len(t, got, 1)
	assert.False(t, got[0].HideRefreshControl, "the list refreshes")

	do(h, http.MethodPost, "/credentials", map[string][]string{"label": {"ci"}}, nil)
	require.Len(t, got, 2)
	require.NotNil(t, got[1].Created)
	assert.True(t, got[1].HideRefreshControl, "a refresh would drop the secret shown once")
}

func TestPartialRequestWithoutSessionGets401(t *testing.T) {
	store := credentials.NewMemoryCredentialStore()
	h := newServer(t, store).SetAuth(ui.Auth{Service: "sqs", Authenticate: ui.CredentialStoreAuthenticator(store)}).Handler()

	rec := do(h, http.MethodGet, "/credentials", nil, nil)
	assert.Equal(t, http.StatusSeeOther, rec.Code, "a navigation goes to the sign-in page")

	rec = do(h, http.MethodGet, "/credentials", nil, func(r *http.Request) { r.Header.Set(ui.PartialHeader, "1") })
	assert.Equal(t, http.StatusUnauthorized, rec.Code, "the Refresh control shows Session expired instead of a login form")
	assert.Empty(t, rec.Header().Get("Location"))
}

func TestPartialRequestWithSessionRendersThePage(t *testing.T) {
	h := newServer(t, credentials.NewMemoryCredentialStore()).SetAuth(ui.Auth{Service: "sqs", Tokens: []string{token}}).Handler()
	rec := do(h, http.MethodGet, "/", nil, func(r *http.Request) {
		r.Header.Set(ui.PartialHeader, "1")
		r.Header.Set("Authorization", "Bearer "+token)
	})
	assert.Equal(t, http.StatusOK, rec.Code)
}
