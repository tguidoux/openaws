package tests

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

func TestGroupServicesOrdersByConsoleCategory(t *testing.T) {
	groups := ui.GroupServices([]ui.ServiceLink{
		{Name: "iam", Title: "OpenIAM"},
		{Name: "ssm", Title: "OpenSSM"},
		{Name: "s3", Title: "OpenS3"},
		{Name: "cloudwatch", Title: "OpenCloudWatch"},
		{Name: "custom", Title: "Custom"},
	})
	var cats []string
	for _, g := range groups {
		cats = append(cats, g.Category)
	}
	assert.Equal(t, []string{"Storage", "Management and governance", "Security, identity and compliance", "Other"}, cats)
	assert.Equal(t, "OpenCloudWatch", groups[1].Services[0].Title, "services in a category are sorted by title")
}

func TestRenderTopBarMarksTheActiveService(t *testing.T) {
	html := ui.RenderTopBar(ui.TopBar{
		Brand:    "acme",
		Active:   "sqs",
		Services: []ui.ServiceLink{{Name: "sqs", Title: "OpenSQS", Href: "/services/sqs/"}},
		Links:    []ui.NavLink{{Key: "keys", Href: "/access-keys", Text: "Access keys"}},
		SignOut:  true,
		Console:  true,
	})
	assert.Contains(t, html, `oa-console-wrap`)
	assert.Contains(t, html, `<a class="oa-side-item active" href="/services/sqs/"`, "the current service is marked in the sidebar")
	assert.Contains(t, html, `action="/logout"`)
	assert.Contains(t, html, `data-theme-toggle`)
}

func TestRenderTopBarStandaloneHasNoServicesMenu(t *testing.T) {
	html := ui.RenderTopBar(ui.TopBar{})
	assert.Contains(t, html, `openaws`)
	assert.NotContains(t, html, `oa-side-services`)
	assert.NotContains(t, html, `oa-console-wrap`)
}

func TestStaticAssetsAreServed(t *testing.T) {
	h := ui.StaticHandler()
	for _, path := range []string{"/static/style.css", "/static/app.js", "/static/cells.js", "/static/motion.js", "/static/theme.js", "/static/lib/gsap.min.js"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusOK, rec.Code, path)
	}
}

func TestLayoutRendersTheShell(t *testing.T) {
	pages := ui.ParsePages(map[string]string{"p.html": `{{define "content"}}<p>hello</p>{{end}}`}, nil)
	var b strings.Builder
	err := pages["p.html"].ExecuteTemplate(&b, "layout", &ui.Page{
		Base:  ui.Base{ServiceName: "OpenX", NavLinks: []ui.NavLink{{Key: "home", Href: "/", Text: "Things"}}},
		Title: "Things", Nav: "home",
	})
	assert.NoError(t, err)
	out := b.String()
	assert.Contains(t, out, `class="oa-sidenav"`)
	assert.Contains(t, out, `class="oa-panel"`, "the page content sits in the inset panel")
	assert.Contains(t, out, `class="nav-link active"`)
	assert.Contains(t, out, `href="/credentials"`, "built-in pages stay in the side navigation")
	assert.Contains(t, out, `<p>hello</p>`)
}

func TestNotFoundPageForBrowsers(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/thing", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"missing"}`, http.StatusNotFound)
	})
	h := ui.WithNotFoundPage(mux)

	req := httptest.NewRequest(http.MethodGet, "/nope", nil)
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/html")
	assert.Contains(t, rec.Body.String(), "Page not found")
	assert.NotContains(t, rec.Body.String(), "404 page not found")

	req = httptest.NewRequest(http.MethodGet, "/nope", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, "404 page not found\n", rec.Body.String(), "non-browser clients keep the plain response")
}

func TestInitials(t *testing.T) {
	assert.Equal(t, "MA", ui.Initials("Mistral AI"))
	assert.Equal(t, "OP", ui.Initials("openaws"))
	assert.Equal(t, "O", ui.Initials(""))
}
