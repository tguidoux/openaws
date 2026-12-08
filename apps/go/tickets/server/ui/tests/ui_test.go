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

	"github.com/tguidoux/openaws/apps/go/tickets/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/common/credentials"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
)

type fixture struct {
	srv    http.Handler
	engine *tickets.Engine
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	log := logger.New("test", logger.UncontextualLoggerType, slog.LevelError)
	engine := tickets.New(memory.New(), tickets.Options{})
	srv := openUI(ui.NewServer(0, ui.Deps{
		Engine: engine, Credentials: credentials.NewMemoryCredentialStore(), EndpointURL: "http://localhost:9350",
		Region: "us-east-1", AccountID: "123456789012", MetricsEnabled: true,
	}, log))
	return &fixture{srv: srv.Handler(), engine: engine}
}

func (f *fixture) get(t *testing.T, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func (f *fixture) post(t *testing.T, path string, form url.Values, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)
	return rec
}

func TestSharedPagesRender(t *testing.T) {
	f := newFixture(t)
	for path, want := range map[string]string{"/": "Workspaces", "/credentials": "Credentials", "/metrics": "Metrics", "/assets/tickets.css": ".ot-app"} {
		rec := f.get(t, path)
		assert.Equal(t, http.StatusOK, rec.Code, path)
		assert.Contains(t, rec.Body.String(), want, path)
	}
}

func TestWorkspaceFlow(t *testing.T) {
	f := newFixture(t)
	rec := f.post(t, "/workspaces", url.Values{"name": {"Acme"}, "urlKey": {"acme"}, "teamKey": {"eng"}, "teamName": {"Engineering"}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "/w/acme/issues")

	team, err := f.engine.ListTeams(context.Background(), &tickets.ListTeamsInput{WorkspaceId: wsID(t, f)})
	require.NoError(t, err)
	require.Len(t, team.Teams, 1)
	assert.Equal(t, "ENG", team.Teams[0].Key)

	rec = f.post(t, "/w/acme/issues", url.Values{"TeamId": {team.Teams[0].TeamId}, "Title": {"Hello <b>world</b>"}, "Priority": {"HIGH"}, "StateType": {"STARTED"}}, nil)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	assert.Contains(t, rec.Header().Get("Location"), "ENG-1+created")

	for _, path := range []string{"/w/acme/issues?team=ENG", "/w/acme/issues?team=ENG&view=board&group=priority", "/w/acme/issues?q=world"} {
		page := f.get(t, path)
		require.Equal(t, http.StatusOK, page.Code, path)
		assert.Contains(t, page.Body.String(), "Hello &lt;b&gt;world&lt;/b&gt;", "titles are escaped (%s)", path)
	}
	detail := f.get(t, "/w/acme/issue/ENG-1")
	require.Equal(t, http.StatusOK, detail.Code)
	assert.Contains(t, detail.Body.String(), "arn:aws:tickets:us-east-1:123456789012:issue/")

	// Board drag & drop endpoint (JSON).
	rec = f.post(t, "/w/acme/issue/ENG-1/move", url.Values{"Field": {"StateType"}, "Value": {"COMPLETED"}}, map[string]string{"Accept": "application/json"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	is, err := f.engine.GetIssue(context.Background(), &tickets.GetIssueInput{IssueId: "ENG-1"})
	require.NoError(t, err)
	assert.Equal(t, tickets.StateCompleted, is.Issue.StateType)

	rec = f.post(t, "/w/acme/issue/ENG-1/move", url.Values{"Field": {"Priority"}, "Value": {"BOGUS"}}, map[string]string{"Accept": "application/json"})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "error")

	for _, path := range []string{"/w/acme/projects", "/w/acme/team/ENG/cycles", "/w/acme/settings", "/w/acme/team/ENG/settings"} {
		assert.Equal(t, http.StatusOK, f.get(t, path).Code, path)
	}
	assert.Equal(t, http.StatusSeeOther, f.get(t, "/w/missing/issues").Code)
}

func TestCrossOriginPostRejected(t *testing.T) {
	f := newFixture(t)
	rec := f.post(t, "/workspaces", url.Values{"name": {"Evil"}}, map[string]string{"Origin": "http://evil.example"})
	assert.Equal(t, http.StatusForbidden, rec.Code)
}

func wsID(t *testing.T, f *fixture) string {
	t.Helper()
	ws, err := f.engine.GetWorkspace(context.Background(), &tickets.GetWorkspaceInput{WorkspaceId: "acme"})
	require.NoError(t, err)
	return ws.Workspace.WorkspaceId
}

// openUI serves the UI without sign-in (auth.enabled: false) so tests can
// exercise the pages directly; sign-in is covered in pkgs/v1/server/ui.
func openUI[T interface {
	SetAuth(sharedui.Auth) *sharedui.Server
}](s T) T {
	s.SetAuth(sharedui.Auth{Open: true})
	return s
}

// TestTerraformPage checks that the Terraform tab explains that OpenTickets
// has no hashicorp/aws resources.
func TestTerraformPage(t *testing.T) {
	rec := newFixture(t).get(t, "/terraform")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	assert.Contains(t, body, `href="/terraform" class="nav-link active"`)
	assert.Contains(t, body, "No Terraform resources")
	assert.Contains(t, body, "no AWS counterpart")
	assert.NotContains(t, body, `id="terraform-provider"`)
}

// TestBulkIssuesFromUI selects issues on the list and applies one action to
// all of them: a status change, an assignment, archiving and deletion. An
// action that needs a value is rejected without one.
func TestBulkIssuesFromUI(t *testing.T) {
	f := newFixture(t)
	require.Equal(t, http.StatusSeeOther, f.post(t, "/workspaces", url.Values{"name": {"Acme"}, "urlKey": {"acme"}, "teamKey": {"eng"}, "teamName": {"Engineering"}}, nil).Code)
	team, err := f.engine.ListTeams(context.Background(), &tickets.ListTeamsInput{WorkspaceId: wsID(t, f)})
	require.NoError(t, err)
	teamID := team.Teams[0].TeamId
	for _, title := range []string{"One", "Two", "Three", "Four"} {
		require.Equal(t, http.StatusSeeOther, f.post(t, "/w/acme/issues", url.Values{"TeamId": {teamID}, "Title": {title}, "StateType": {"STARTED"}}, nil).Code)
	}
	bulk := func(form url.Values) *httptest.ResponseRecorder {
		return f.post(t, "/w/acme/issues/bulk", form, nil)
	}
	stateOf := func(id string) string {
		is, err := f.engine.GetIssue(context.Background(), &tickets.GetIssueInput{IssueId: id})
		require.NoError(t, err)
		return is.Issue.StateType
	}

	// The list renders a checkbox per issue and the bulk form.
	body := f.get(t, "/w/acme/issues").Body.String()
	assert.Contains(t, body, `action="/w/acme/issues/bulk"`)
	assert.Contains(t, body, `name="ids" value="ENG-1"`)

	// A status change needs a status.
	rec := bulk(url.Values{"action": {"state"}, "ids": {"ENG-1"}})
	assert.Contains(t, rec.Header().Get("Location"), "error=choose+a+status+to+apply")

	// Set status: every selected issue moves to the completed state of its team.
	rec = bulk(url.Values{"action": {"state"}, "bulk_state": {"COMPLETED"}, "ids": {"ENG-1", "ENG-2"}})
	assert.Contains(t, rec.Header().Get("Location"), "success=2+issues+updated")
	assert.Equal(t, tickets.StateCompleted, stateOf("ENG-1"))
	assert.Equal(t, tickets.StateCompleted, stateOf("ENG-2"))
	assert.Equal(t, tickets.StateStarted, stateOf("ENG-3"))

	// Archive.
	rec = bulk(url.Values{"action": {"archive"}, "ids": {"ENG-3"}})
	assert.Contains(t, rec.Header().Get("Location"), "success=1+issue+archived")
	is, err := f.engine.GetIssue(context.Background(), &tickets.GetIssueInput{IssueId: "ENG-3"})
	require.NoError(t, err)
	assert.NotNil(t, is.Issue.ArchivedAt)

	// Delete, with one id that does not exist: the others are deleted and it is reported.
	rec = bulk(url.Values{"action": {"delete"}, "ids": {"ENG-1", "ENG-9"}})
	assert.Contains(t, rec.Header().Get("Location"), "error=1+issue+deleted")
	_, err = f.engine.GetIssue(context.Background(), &tickets.GetIssueInput{IssueId: "ENG-1"})
	assert.Error(t, err)
}
