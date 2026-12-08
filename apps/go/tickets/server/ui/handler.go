package ui

import (
	"context"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/logger"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// actorCookie keeps the member the UI acts as.
const actorCookie = "opentickets_actor"

type handler struct {
	deps      Deps
	engine    *tickets.Engine
	log       logger.LoggerInterface
	templates map[string]*template.Template
}

// page is the data passed to every template.
type page struct {
	*sharedui.Page
	*sharedui.CredentialsPage
	*sharedui.MetricPage
	*sharedui.TerraformPage
	// App is the workspace context (nil on pages outside a workspace).
	App *appContext
}

// appContext is the workspace data shared by every page of a workspace
// (sidebar, pickers, ID -> name lookups).
type appContext struct {
	Workspace    *tickets.Workspace
	Workspaces   []*tickets.Workspace
	Teams        []*tickets.Team
	TeamByID     map[string]*tickets.Team
	Members      []*tickets.Member
	MemberByID   map[string]*tickets.Member
	Labels       []*tickets.Label
	LabelByID    map[string]*tickets.Label
	Projects     []*tickets.Project
	ProjectByID  map[string]*tickets.Project
	StatesByTeam map[string][]*tickets.WorkflowState
	StateByID    map[string]*tickets.WorkflowState
	Actor        *tickets.Member
	// Section highlights the sidebar entry ("my", "issues", "projects", ...).
	Section string
	// TeamKey is the team selected in the sidebar ("" = all teams).
	TeamKey string
	// Base is the root path of the workspace ("/w/<urlKey>").
	Base string
	// Path is the current request URI without flash parameters (used as
	// the "back" target of forms).
	Path string
	// NewIssue holds the defaults of the new-issue dialog for this page.
	NewIssue newIssueDefaults
}

// newIssueDefaults pre-fills the new-issue dialog (current team, project,
// cycle or parent issue).
type newIssueDefaults struct {
	TeamId    string
	ProjectId string
	CycleId   string
	ParentId  string
	ParentRef string
}

func (h *handler) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", h.index)
	mux.HandleFunc("POST /workspaces", h.createWorkspace)
	mux.HandleFunc("GET /w/{ws}", h.workspaceHome)
	mux.HandleFunc("POST /w/{ws}/actor", h.setActor)

	mux.HandleFunc("GET /w/{ws}/issues", h.issues)
	mux.HandleFunc("POST /w/{ws}/issues", h.createIssue)
	mux.HandleFunc("GET /w/{ws}/issue/{id}", h.issue)
	mux.HandleFunc("POST /w/{ws}/issue/{id}/update", h.updateIssue)
	mux.HandleFunc("POST /w/{ws}/issue/{id}/move", h.moveIssue)
	mux.HandleFunc("POST /w/{ws}/issues/bulk", h.bulkIssues)
	mux.HandleFunc("POST /w/{ws}/issue/{id}/archive", h.archiveIssue)
	mux.HandleFunc("POST /w/{ws}/issue/{id}/unarchive", h.unarchiveIssue)
	mux.HandleFunc("POST /w/{ws}/issue/{id}/delete", h.deleteIssue)
	mux.HandleFunc("POST /w/{ws}/issue/{id}/comments", h.createComment)
	mux.HandleFunc("POST /w/{ws}/issue/{id}/comments/{cid}/delete", h.deleteComment)
	mux.HandleFunc("POST /w/{ws}/issue/{id}/relations", h.createRelation)
	mux.HandleFunc("POST /w/{ws}/issue/{id}/relations/{rid}/delete", h.deleteRelation)

	mux.HandleFunc("GET /w/{ws}/projects", h.projects)
	mux.HandleFunc("POST /w/{ws}/projects", h.createProject)
	mux.HandleFunc("GET /w/{ws}/project/{id}", h.project)
	mux.HandleFunc("POST /w/{ws}/project/{id}/update", h.updateProject)
	mux.HandleFunc("POST /w/{ws}/project/{id}/delete", h.deleteProject)
	mux.HandleFunc("POST /w/{ws}/project/{id}/milestones", h.createMilestone)
	mux.HandleFunc("POST /w/{ws}/project/{id}/milestones/{mid}/delete", h.deleteMilestone)

	mux.HandleFunc("GET /w/{ws}/team/{team}/cycles", h.cycles)
	mux.HandleFunc("POST /w/{ws}/team/{team}/cycles", h.createCycle)
	mux.HandleFunc("GET /w/{ws}/cycle/{id}", h.cycle)
	mux.HandleFunc("POST /w/{ws}/cycle/{id}/complete", h.completeCycle)
	mux.HandleFunc("POST /w/{ws}/cycle/{id}/delete", h.deleteCycle)

	mux.HandleFunc("GET /w/{ws}/settings", h.settings)
	mux.HandleFunc("POST /w/{ws}/settings/workspace", h.updateWorkspace)
	mux.HandleFunc("POST /w/{ws}/settings/delete", h.deleteWorkspace)
	mux.HandleFunc("POST /w/{ws}/members", h.createMember)
	mux.HandleFunc("POST /w/{ws}/members/{id}/update", h.updateMember)
	mux.HandleFunc("POST /w/{ws}/members/{id}/delete", h.deleteMember)
	mux.HandleFunc("POST /w/{ws}/teams", h.createTeam)
	mux.HandleFunc("GET /w/{ws}/team/{team}/settings", h.teamSettings)
	mux.HandleFunc("POST /w/{ws}/team/{team}/update", h.updateTeam)
	mux.HandleFunc("POST /w/{ws}/team/{team}/delete", h.deleteTeam)
	mux.HandleFunc("POST /w/{ws}/team/{team}/members", h.addTeamMember)
	mux.HandleFunc("POST /w/{ws}/team/{team}/members/{mid}/delete", h.removeTeamMember)
	mux.HandleFunc("POST /w/{ws}/team/{team}/states", h.createState)
	mux.HandleFunc("POST /w/{ws}/team/{team}/states/{sid}/update", h.updateState)
	mux.HandleFunc("POST /w/{ws}/team/{team}/states/{sid}/delete", h.deleteState)
	mux.HandleFunc("POST /w/{ws}/labels", h.createLabel)
	mux.HandleFunc("POST /w/{ws}/labels/{id}/delete", h.deleteLabel)
	mux.HandleFunc("POST /w/{ws}/webhooks", h.createWebhook)
	mux.HandleFunc("GET /w/{ws}/webhook/{id}", h.webhook)
	mux.HandleFunc("POST /w/{ws}/webhook/{id}/update", h.updateWebhook)
	mux.HandleFunc("POST /w/{ws}/webhook/{id}/test", h.testWebhook)
	mux.HandleFunc("POST /w/{ws}/webhook/{id}/delete", h.deleteWebhook)
}

func (h *handler) render(w http.ResponseWriter, name string, p *page) {
	p.Page.Base = base
	p.Page.MetricsEnabled = h.deps.MetricsEnabled
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := h.templates[name].ExecuteTemplate(w, "layout", p); err != nil {
		h.log.Errorf("template execution failed for %s: %v", name, err)
	}
}

// newPage builds the page data with flash messages from the query string.
func newPage(r *http.Request, title, nav string, app *appContext, data any) *page {
	return &page{
		Page: &sharedui.Page{
			Title: title, Nav: nav, Data: data,
			Error: r.URL.Query().Get("error"), Success: r.URL.Query().Get("success"),
		},
		App: app,
	}
}

// ctx returns the request context carrying the acting member, so the
// engine attributes changes to them.
func (h *handler) ctx(r *http.Request) context.Context {
	c, err := r.Cookie(actorCookie)
	if err != nil || c.Value == "" {
		return r.Context()
	}
	return types.WithCaller(r.Context(), types.Caller{MemberID: c.Value, Name: "ui"})
}

// loadApp loads the workspace named by the {ws} path value with the data
// shared by every workspace page. It writes a 404 page and returns nil when
// the workspace does not exist.
func (h *handler) loadApp(w http.ResponseWriter, r *http.Request, section string) *appContext {
	ctx := h.ctx(r)
	ws, err := h.engine.GetWorkspace(ctx, &tickets.GetWorkspaceInput{WorkspaceId: r.PathValue("ws")})
	if err != nil {
		http.Redirect(w, r, "/?error="+url.QueryEscape(types.AsError(err).Message()), http.StatusSeeOther)
		return nil
	}
	app := &appContext{
		Workspace: ws.Workspace, Section: section, Base: "/w/" + ws.Workspace.UrlKey, Path: cleanPath(r),
		TeamByID: map[string]*tickets.Team{}, MemberByID: map[string]*tickets.Member{},
		LabelByID: map[string]*tickets.Label{}, ProjectByID: map[string]*tickets.Project{},
		StatesByTeam: map[string][]*tickets.WorkflowState{}, StateByID: map[string]*tickets.WorkflowState{},
	}
	wsID := ws.Workspace.WorkspaceId
	if all, err := h.engine.ListWorkspaces(ctx, &tickets.ListInput{MaxResults: types.MaxMaxResults}); err == nil {
		app.Workspaces = all.Workspaces
	}
	if teams, err := h.engine.ListTeams(ctx, &tickets.ListTeamsInput{WorkspaceId: wsID, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}}); err == nil {
		app.Teams = teams.Teams
	}
	for _, t := range app.Teams {
		app.TeamByID[t.TeamId] = t
		if st, err := h.engine.ListWorkflowStates(ctx, &tickets.ListWorkflowStatesInput{TeamId: t.TeamId}); err == nil {
			app.StatesByTeam[t.TeamId] = st.WorkflowStates
			for _, s := range st.WorkflowStates {
				app.StateByID[s.StateId] = s
			}
		}
	}
	if members, err := h.engine.ListMembers(ctx, &tickets.ListMembersInput{WorkspaceId: wsID, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}}); err == nil {
		app.Members = members.Members
	}
	for _, m := range app.Members {
		app.MemberByID[m.MemberId] = m
	}
	if labels, err := h.engine.ListLabels(ctx, &tickets.ListLabelsInput{WorkspaceId: wsID, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}}); err == nil {
		app.Labels = labels.Labels
	}
	for _, l := range app.Labels {
		app.LabelByID[l.LabelId] = l
	}
	if projects, err := h.engine.ListProjects(ctx, &tickets.ListProjectsInput{WorkspaceId: wsID, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}}); err == nil {
		app.Projects = projects.Projects
	}
	for _, p := range app.Projects {
		app.ProjectByID[p.ProjectId] = p
	}
	if c, err := r.Cookie(actorCookie); err == nil {
		if m := app.MemberByID[c.Value]; m != nil && m.Active {
			app.Actor = m
		}
	}
	return app
}

// cleanPath returns the request URI without the flash parameters.
func cleanPath(r *http.Request) string {
	q := r.URL.Query()
	q.Del("success")
	q.Del("error")
	if len(q) == 0 {
		return r.URL.Path
	}
	return r.URL.Path + "?" + q.Encode()
}

// teamByKey finds a team of the workspace by key.
func (a *appContext) teamByKey(key string) *tickets.Team {
	for _, t := range a.Teams {
		if strings.EqualFold(t.Key, key) {
			return t
		}
	}
	return nil
}

// ActiveMembers returns the members that can be assigned.
func (a *appContext) ActiveMembers() []*tickets.Member {
	var out []*tickets.Member
	for _, m := range a.Members {
		if m.Active {
			out = append(out, m)
		}
	}
	return out
}

// TeamLabels returns the labels available to a team.
func (a *appContext) TeamLabels(teamID string) []*tickets.Label {
	var out []*tickets.Label
	for _, l := range a.Labels {
		if l.TeamId == "" || l.TeamId == teamID {
			out = append(out, l)
		}
	}
	return out
}

// OpenProjects returns projects that are not completed or canceled.
func (a *appContext) OpenProjects() []*tickets.Project {
	var out []*tickets.Project
	for _, p := range a.Projects {
		if p.State != tickets.ProjectCompleted && p.State != tickets.ProjectCanceled {
			out = append(out, p)
		}
	}
	return out
}

// MemberName returns a member's display name ("" for unknown).
func (a *appContext) MemberName(id string) string {
	if m := a.MemberByID[id]; m != nil {
		return m.DisplayName
	}
	return ""
}

// redirect sends the browser to path with a flash message.
func redirect(w http.ResponseWriter, r *http.Request, path, key, msg string) {
	if msg != "" {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		path += sep + key + "=" + url.QueryEscape(msg)
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

// done redirects to path with err as an error flash, or with success.
func done(w http.ResponseWriter, r *http.Request, path string, err error, success string) {
	if err != nil {
		redirect(w, r, path, "error", types.AsError(err).Message())
		return
	}
	redirect(w, r, path, "success", success)
}

// back returns the "back" form value when it is a local path, else def.
func back(r *http.Request, def string) string {
	b := r.FormValue("back")
	if strings.HasPrefix(b, "/") && !strings.HasPrefix(b, "//") {
		return b
	}
	return def
}

func formOpt(r *http.Request, name string) *string {
	if _, ok := r.PostForm[name]; !ok {
		return nil
	}
	v := strings.TrimSpace(r.PostFormValue(name))
	return &v
}

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	list, err := h.engine.ListWorkspaces(h.ctx(r), &tickets.ListInput{MaxResults: types.MaxMaxResults})
	p := newPage(r, "Workspaces", "home", nil, nil)
	if err != nil {
		p.Error = err.Error()
	}
	type wsCard struct {
		*tickets.Workspace
		Teams, Issues int
	}
	var cards []wsCard
	if list != nil {
		for _, ws := range list.Workspaces {
			c := wsCard{Workspace: ws}
			if t, err := h.engine.ListTeams(r.Context(), &tickets.ListTeamsInput{WorkspaceId: ws.WorkspaceId, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}}); err == nil {
				c.Teams = len(t.Teams)
				for _, team := range t.Teams {
					c.Issues += team.IssueCount
				}
			}
			cards = append(cards, c)
		}
	}
	p.Data = map[string]any{"Workspaces": cards, "Endpoint": h.deps.EndpointURL, "Region": h.deps.Region}
	p.CLIEnvVars = "export AWS_ENDPOINT_URL=" + h.deps.EndpointURL + "\nexport AWS_DEFAULT_REGION=" + h.deps.Region
	h.render(w, "index.html", p)
}

func (h *handler) createWorkspace(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	out, err := h.engine.CreateWorkspace(h.ctx(r), &tickets.CreateWorkspaceInput{
		Name: strings.TrimSpace(r.FormValue("name")), UrlKey: strings.TrimSpace(r.FormValue("urlKey")),
	})
	if err != nil {
		done(w, r, "/", err, "")
		return
	}
	ws := out.Workspace
	if key := strings.ToUpper(strings.TrimSpace(r.FormValue("teamKey"))); key != "" {
		name := strings.TrimSpace(r.FormValue("teamName"))
		if name == "" {
			name = key
		}
		if _, err := h.engine.CreateTeam(h.ctx(r), &tickets.CreateTeamInput{WorkspaceId: ws.WorkspaceId, Key: key, Name: name}); err != nil {
			done(w, r, "/w/"+ws.UrlKey+"/settings", err, "")
			return
		}
	}
	redirect(w, r, "/w/"+ws.UrlKey+"/issues", "success", "Workspace created")
}

func (h *handler) workspaceHome(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "")
	if app == nil {
		return
	}
	if len(app.Teams) == 0 {
		redirect(w, r, app.Base+"/settings", "success", "Create a team to start tracking issues")
		return
	}
	http.Redirect(w, r, app.Base+"/issues?team="+url.QueryEscape(app.Teams[0].Key), http.StatusSeeOther)
}

// setActor selects the member the UI acts as (cookie).
func (h *handler) setActor(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	http.SetCookie(w, &http.Cookie{
		Name: actorCookie, Value: r.FormValue("member"), Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: 365 * 24 * 3600,
	})
	http.Redirect(w, r, back(r, "/w/"+r.PathValue("ws")+"/issues"), http.StatusSeeOther)
}

// statesOfType returns the first state of the given type in a team.
func (a *appContext) statesOfType(teamID, typ string) *tickets.WorkflowState {
	for _, s := range a.StatesByTeam[teamID] {
		if s.Type == typ {
			return s
		}
	}
	return nil
}
