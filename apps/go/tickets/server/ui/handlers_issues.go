package ui

import (
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// issueGroup is one list section / board column.
type issueGroup struct {
	Key    string
	Name   string
	State  *tickets.WorkflowState
	Type   string
	Issues []*tickets.Issue
	// Drop is the form value sent when a card is dropped on the column.
	DropField string
	DropValue string
}

// issuesView is the data of the issue list / board page.
type issuesView struct {
	Team    *tickets.Team
	Title   string
	View    string
	Group   string
	Filters url.Values
	Groups  []*issueGroup
	Total   int
	// Query is the current query string (without view/group) for links.
	Query string
	// Path is the page the toolbar links point to.
	Path string
	// Cycle and Project scope the list (cycle/project pages reuse it).
	Archived bool
	// Filtered is true when a filter narrows the list (team, state, priority,
	// project, cycle, assignee or search): an empty list then says to clear
	// the filter instead of creating an issue.
	Filtered bool
	Mine     bool
}

func (h *handler) issues(w http.ResponseWriter, r *http.Request) {
	section := "issues"
	q := r.URL.Query()
	if q.Get("assignee") == "me" {
		section = "my"
	}
	app := h.loadApp(w, r, section)
	if app == nil {
		return
	}
	v := h.buildIssuesView(r, app, q, nil)
	h.render(w, "issues.html", newPage(r, v.Title, "", app, v))
}

// buildIssuesView lists and groups issues for the filters in q. scope adds
// fixed filters (cycle/project pages).
func (h *handler) buildIssuesView(r *http.Request, app *appContext, q url.Values, scope *tickets.IssueFilter) *issuesView {
	v := &issuesView{View: q.Get("view"), Group: q.Get("group"), Filters: q, Archived: q.Get("archived") == "1"}
	if v.View != "board" {
		v.View = "list"
	}
	f := &tickets.IssueFilter{}
	if scope != nil {
		*f = *scope
	}
	v.Title = "All issues"
	if key := q.Get("team"); key != "" {
		if t := app.teamByKey(key); t != nil {
			v.Team = t
			app.TeamKey = t.Key
			app.NewIssue.TeamId = t.TeamId
			f.TeamIds = []string{t.TeamId}
			v.Title = t.Name
		}
	}
	switch a := q.Get("assignee"); a {
	case "":
	case "me":
		v.Mine = true
		v.Title = "My issues"
		if app.Actor != nil {
			f.AssigneeIds = []string{app.Actor.MemberId}
		} else {
			f.AssigneeIds = []string{"-"}
		}
	case "none":
		no := false
		f.Assigned = &no
	default:
		f.AssigneeIds = []string{a}
	}
	if l := q.Get("label"); l != "" {
		f.LabelIds = []string{l}
	}
	if p := q.Get("priority"); p != "" {
		f.Priorities = []string{p}
	}
	if p := q.Get("project"); p != "" && f.ProjectId == "" {
		f.ProjectId = p
	}
	if c := q.Get("cycle"); c != "" && f.CycleId == "" {
		f.CycleId = c
	}
	if s := q.Get("state"); s != "" {
		f.StateTypes = []string{s}
	}
	sortBy := tickets.SortPriority
	if s := q.Get("sort"); s != "" {
		sortBy = s
	}
	out, err := h.engine.ListIssues(h.ctx(r), &tickets.ListIssuesInput{
		WorkspaceId: app.Workspace.WorkspaceId, Filter: f, Query: q.Get("q"),
		IncludeArchived: v.Archived, SortBy: sortBy, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults},
	})
	var issues []*tickets.Issue
	if err == nil {
		issues = out.Issues
		for out.NextToken != "" && len(issues) < 2000 {
			out, err = h.engine.ListIssues(h.ctx(r), &tickets.ListIssuesInput{
				WorkspaceId: app.Workspace.WorkspaceId, Filter: f, Query: q.Get("q"), IncludeArchived: v.Archived,
				SortBy: sortBy, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults, NextToken: out.NextToken},
			})
			if err != nil {
				break
			}
			issues = append(issues, out.Issues...)
		}
	}
	v.Total = len(issues)
	v.Groups = groupIssues(app, v, issues)
	rest := url.Values{}
	for k, vals := range q {
		if k != "view" && k != "group" && k != "success" && k != "error" {
			rest[k] = vals
		}
	}
	v.Query = rest.Encode()
	v.Path = r.URL.Path
	for k := range rest {
		if k != "archived" && k != "sort" {
			v.Filtered = true
		}
	}
	return v
}

// Link returns the current page with another layout and grouping.
func (v *issuesView) Link(view, group string) template.URL {
	q, _ := url.ParseQuery(v.Query)
	q.Set("view", view)
	q.Set("group", group)
	return template.URL(v.Path + "?" + q.Encode())
}

func groupIssues(app *appContext, v *issuesView, issues []*tickets.Issue) []*issueGroup {
	var groups []*issueGroup
	index := map[string]*issueGroup{}
	add := func(g *issueGroup) {
		groups = append(groups, g)
		index[g.Key] = g
	}
	keyOf := func(is *tickets.Issue) string { return is.StateType }
	switch v.Group {
	case "priority":
		for _, p := range tickets.Priorities {
			add(&issueGroup{Key: p, Name: priorityLabel(p), DropField: "Priority", DropValue: p})
		}
		keyOf = func(is *tickets.Issue) string { return is.Priority }
	case "assignee":
		add(&issueGroup{Key: "", Name: "No assignee", DropField: "AssigneeId", DropValue: ""})
		for _, m := range app.ActiveMembers() {
			add(&issueGroup{Key: m.MemberId, Name: m.DisplayName, DropField: "AssigneeId", DropValue: m.MemberId})
		}
		keyOf = func(is *tickets.Issue) string { return is.AssigneeId }
	case "project":
		add(&issueGroup{Key: "", Name: "No project", DropField: "ProjectId", DropValue: ""})
		for _, p := range app.Projects {
			add(&issueGroup{Key: p.ProjectId, Name: p.Name, DropField: "ProjectId", DropValue: p.ProjectId})
		}
		keyOf = func(is *tickets.Issue) string { return is.ProjectId }
	default:
		v.Group = "state"
		if v.Team != nil {
			for _, s := range app.StatesByTeam[v.Team.TeamId] {
				add(&issueGroup{Key: s.StateId, Name: s.Name, State: s, Type: s.Type, DropField: "StateId", DropValue: s.StateId})
			}
			keyOf = func(is *tickets.Issue) string { return is.StateId }
		} else {
			for _, t := range tickets.StateTypes {
				add(&issueGroup{Key: t, Name: stateTypeName(t), Type: t, DropField: "StateType", DropValue: t})
			}
		}
	}
	for _, is := range issues {
		g := index[keyOf(is)]
		if g == nil {
			continue
		}
		g.Issues = append(g.Issues, is)
	}
	if v.View == "list" {
		// Hide empty sections in the list; the board keeps every column
		// (except empty canceled ones, like Linear).
		var out []*issueGroup
		for _, g := range groups {
			if len(g.Issues) > 0 {
				out = append(out, g)
			}
		}
		return out
	}
	var out []*issueGroup
	for _, g := range groups {
		if len(g.Issues) == 0 && g.Type == tickets.StateCanceled {
			continue
		}
		out = append(out, g)
	}
	return out
}

func (h *handler) createIssue(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "issues")
	if app == nil {
		return
	}
	_ = r.ParseForm()
	in := &tickets.CreateIssueInput{
		TeamId: r.FormValue("TeamId"), Title: strings.TrimSpace(r.FormValue("Title")),
		Description: r.FormValue("Description"), StateId: r.FormValue("StateId"),
		Priority: r.FormValue("Priority"), AssigneeId: r.FormValue("AssigneeId"),
		ProjectId: r.FormValue("ProjectId"), CycleId: r.FormValue("CycleId"),
		ParentId: r.FormValue("ParentId"), DueDate: r.FormValue("DueDate"),
		LabelIds: r.Form["LabelIds"],
	}
	if est := r.FormValue("Estimate"); est != "" {
		if n, err := strconv.Atoi(est); err == nil {
			in.Estimate = &n
		}
	}
	if in.StateId == "" && r.FormValue("StateType") != "" {
		if s := app.statesOfType(in.TeamId, r.FormValue("StateType")); s != nil {
			in.StateId = s.StateId
		}
	}
	out, err := h.engine.CreateIssue(h.ctx(r), in)
	if err != nil {
		done(w, r, back(r, app.Base+"/issues"), err, "")
		return
	}
	done(w, r, back(r, app.Base+"/issues"), nil, out.Issue.Identifier+" created")
}

// issueView is the data of the issue detail page.
type issueView struct {
	Issue      *tickets.Issue
	Team       *tickets.Team
	Parent     *tickets.Issue
	Children   []*tickets.Issue
	Relations  []relationView
	Comments   []*tickets.Comment
	Replies    map[string][]*tickets.Comment
	Events     []*tickets.IssueEvent
	Cycles     []*tickets.Cycle
	Cycle      *tickets.Cycle
	Milestones []*tickets.Milestone
	Tags       []types.Tag
	Path       string
	Timeline   []timelineItem
}

// timelineItem is an activity entry or a top-level comment, in time order.
type timelineItem struct {
	Event   *tickets.IssueEvent
	Comment *tickets.Comment
}

func buildTimeline(events []*tickets.IssueEvent, comments []*tickets.Comment) []timelineItem {
	var out []timelineItem
	for _, ev := range events {
		if ev.Type == tickets.EventCommented || ev.Field == "Identifier" {
			continue
		}
		out = append(out, timelineItem{Event: ev})
	}
	for _, c := range comments {
		out = append(out, timelineItem{Comment: c})
	}
	at := func(t timelineItem) time.Time {
		if t.Event != nil {
			return types.TimeOf(t.Event.CreatedAt)
		}
		return types.TimeOf(t.Comment.CreatedAt)
	}
	sort.SliceStable(out, func(i, j int) bool { return at(out[i]).Before(at(out[j])) })
	return out
}

type relationView struct {
	*tickets.IssueRelation
	Related *tickets.Issue
}

func (h *handler) issue(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "issues")
	if app == nil {
		return
	}
	ctx := h.ctx(r)
	out, err := h.engine.GetIssue(ctx, &tickets.GetIssueInput{IssueId: r.PathValue("id"), WorkspaceId: app.Workspace.WorkspaceId})
	if err != nil {
		done(w, r, app.Base+"/issues", err, "")
		return
	}
	is := out.Issue
	if is.WorkspaceId != app.Workspace.WorkspaceId {
		redirect(w, r, app.Base+"/issues", "error", "Issue not found in this workspace")
		return
	}
	v := &issueView{Issue: is, Team: app.TeamByID[is.TeamId], Replies: map[string][]*tickets.Comment{}, Path: app.Base + "/issue/" + is.Identifier}
	if v.Team != nil {
		app.TeamKey = v.Team.Key
	}
	app.NewIssue = newIssueDefaults{TeamId: is.TeamId, ProjectId: is.ProjectId, CycleId: is.CycleId, ParentId: is.IssueId, ParentRef: is.Identifier}
	if is.ParentId != "" {
		if p, err := h.engine.GetIssue(ctx, &tickets.GetIssueInput{IssueId: is.ParentId}); err == nil {
			v.Parent = p.Issue
		}
	}
	if kids, err := h.engine.ListIssues(ctx, &tickets.ListIssuesInput{WorkspaceId: is.WorkspaceId, Filter: &tickets.IssueFilter{ParentId: is.IssueId}, SortBy: tickets.SortCreatedAt, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}}); err == nil {
		v.Children = kids.Issues
	}
	if rels, err := h.engine.ListIssueRelations(ctx, &tickets.ListIssueRelationsInput{IssueId: is.IssueId}); err == nil {
		for _, rel := range rels.Relations {
			rv := relationView{IssueRelation: rel}
			if o, err := h.engine.GetIssue(ctx, &tickets.GetIssueInput{IssueId: rel.RelatedIssueId}); err == nil {
				rv.Related = o.Issue
			}
			v.Relations = append(v.Relations, rv)
		}
	}
	if cs, err := h.engine.ListComments(ctx, &tickets.ListCommentsInput{IssueId: is.IssueId, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}}); err == nil {
		for _, c := range cs.Comments {
			if c.ParentId == "" {
				v.Comments = append(v.Comments, c)
			} else {
				v.Replies[c.ParentId] = append(v.Replies[c.ParentId], c)
			}
		}
	}
	if evs, err := h.engine.ListIssueEvents(ctx, &tickets.ListIssueEventsInput{IssueId: is.IssueId, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}}); err == nil {
		v.Events = evs.Events
	}
	v.Timeline = buildTimeline(v.Events, v.Comments)
	if cyc, err := h.engine.ListCycles(ctx, &tickets.ListCyclesInput{TeamId: is.TeamId, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}}); err == nil {
		for _, c := range cyc.Cycles {
			if c.CycleId == is.CycleId {
				v.Cycle = c
			}
			if c.Status != tickets.CycleCompleted {
				v.Cycles = append(v.Cycles, c)
			}
		}
	}
	if is.ProjectId != "" {
		if ms, err := h.engine.ListProjectMilestones(ctx, &tickets.ListProjectMilestonesInput{ProjectId: is.ProjectId}); err == nil {
			v.Milestones = ms.ProjectMilestones
		}
	}
	if tags, err := h.engine.ListTagsForResource(ctx, &tickets.ListTagsForResourceInput{ResourceArn: is.Arn}); err == nil {
		v.Tags = tags.Tags
	}
	h.render(w, "issue.html", newPage(r, is.Identifier+" "+is.Title, "", app, v))
}

// updateIssue applies the submitted members (only those present in the form).
func (h *handler) updateIssue(w http.ResponseWriter, r *http.Request) {
	ws := r.PathValue("ws")
	_ = r.ParseForm()
	in := &tickets.UpdateIssueInput{
		IssueId: h.issueRef(r), Title: formOpt(r, "Title"), Description: formOpt(r, "Description"),
		StateId: formOpt(r, "StateId"), Priority: formOpt(r, "Priority"), AssigneeId: formOpt(r, "AssigneeId"),
		ProjectId: formOpt(r, "ProjectId"), MilestoneId: formOpt(r, "MilestoneId"), CycleId: formOpt(r, "CycleId"),
		ParentId: formOpt(r, "ParentId"), DueDate: formOpt(r, "DueDate"), TeamId: formOpt(r, "TeamId"),
	}
	if in.Description != nil {
		d := r.PostFormValue("Description")
		in.Description = &d
	}
	if est := formOpt(r, "Estimate"); est != nil {
		if *est == "" {
			in.ClearEstimate = true
		} else if n, err := strconv.Atoi(*est); err == nil {
			in.Estimate = &n
		}
	}
	if _, ok := r.PostForm["LabelsSubmitted"]; ok {
		labels := r.PostForm["LabelIds"]
		if labels == nil {
			labels = []string{}
		}
		in.LabelIds = &labels
	}
	if l := r.PostFormValue("AddLabelId"); l != "" {
		in.AddLabelIds = []string{l}
	}
	if l := r.PostFormValue("RemoveLabelId"); l != "" {
		in.RemoveLabelIds = []string{l}
	}
	out, err := h.engine.UpdateIssue(h.ctx(r), in)
	path := "/w/" + ws + "/issue/" + r.PathValue("id")
	if err == nil {
		path = "/w/" + ws + "/issue/" + out.Issue.Identifier
	}
	if wantsJSON(r) {
		writeResult(w, err)
		return
	}
	done(w, r, back(r, path), err, "")
}

// moveIssue handles board drag & drop (JSON or form): Field is StateId,
// StateType, Priority, AssigneeId or ProjectId.
func (h *handler) moveIssue(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "issues")
	if app == nil {
		return
	}
	_ = r.ParseForm()
	field, value := r.FormValue("Field"), r.FormValue("Value")
	ctx := h.ctx(r)
	cur, err := h.engine.GetIssue(ctx, &tickets.GetIssueInput{IssueId: r.PathValue("id"), WorkspaceId: app.Workspace.WorkspaceId})
	if err != nil {
		writeResult(w, err)
		return
	}
	in := &tickets.UpdateIssueInput{IssueId: cur.Issue.IssueId}
	switch field {
	case "StateId":
		in.StateId = &value
	case "StateType":
		s := app.statesOfType(cur.Issue.TeamId, value)
		if s == nil {
			writeResult(w, types.NewValidationError("Team has no %s state", value))
			return
		}
		in.StateId = &s.StateId
	case "Priority":
		in.Priority = &value
	case "AssigneeId":
		in.AssigneeId = &value
	case "ProjectId":
		in.ProjectId = &value
	default:
		writeResult(w, types.NewValidationError("Unsupported field %q", field))
		return
	}
	if so := r.FormValue("SortOrder"); so != "" {
		if f, err := strconv.ParseFloat(so, 64); err == nil {
			in.SortOrder = &f
		}
	}
	_, err = h.engine.UpdateIssue(ctx, in)
	writeResult(w, err)
}

func (h *handler) archiveIssue(w http.ResponseWriter, r *http.Request) {
	_, err := h.engine.ArchiveIssue(h.ctx(r), &tickets.GetIssueInput{IssueId: h.issueRef(r)})
	done(w, r, "/w/"+r.PathValue("ws")+"/issue/"+r.PathValue("id"), err, "Issue archived")
}

func (h *handler) unarchiveIssue(w http.ResponseWriter, r *http.Request) {
	_, err := h.engine.UnarchiveIssue(h.ctx(r), &tickets.GetIssueInput{IssueId: h.issueRef(r)})
	done(w, r, "/w/"+r.PathValue("ws")+"/issue/"+r.PathValue("id"), err, "Issue restored")
}

func (h *handler) deleteIssue(w http.ResponseWriter, r *http.Request) {
	err := h.engine.DeleteIssue(h.ctx(r), &tickets.GetIssueInput{IssueId: h.issueRef(r)})
	if err != nil {
		done(w, r, "/w/"+r.PathValue("ws")+"/issue/"+r.PathValue("id"), err, "")
		return
	}
	redirect(w, r, "/w/"+r.PathValue("ws")+"/issues", "success", "Issue deleted")
}

func (h *handler) createComment(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	_, err := h.engine.CreateComment(h.ctx(r), &tickets.CreateCommentInput{
		IssueId: h.issueRef(r), Body: r.FormValue("Body"), ParentId: r.FormValue("ParentId"),
	})
	done(w, r, "/w/"+r.PathValue("ws")+"/issue/"+r.PathValue("id")+"#comments", err, "")
}

func (h *handler) deleteComment(w http.ResponseWriter, r *http.Request) {
	err := h.engine.DeleteComment(h.ctx(r), &tickets.DeleteCommentInput{CommentId: r.PathValue("cid")})
	done(w, r, "/w/"+r.PathValue("ws")+"/issue/"+r.PathValue("id"), err, "Comment deleted")
}

func (h *handler) createRelation(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	_, err := h.engine.CreateIssueRelation(h.ctx(r), &tickets.CreateIssueRelationInput{
		IssueId: h.issueRef(r), RelatedIssueId: strings.TrimSpace(r.FormValue("RelatedIssueId")), Type: r.FormValue("Type"),
	})
	done(w, r, "/w/"+r.PathValue("ws")+"/issue/"+r.PathValue("id"), err, "")
}

func (h *handler) deleteRelation(w http.ResponseWriter, r *http.Request) {
	err := h.engine.DeleteIssueRelation(h.ctx(r), &tickets.DeleteIssueRelationInput{RelationId: r.PathValue("rid")})
	done(w, r, "/w/"+r.PathValue("ws")+"/issue/"+r.PathValue("id"), err, "")
}

// issueRef resolves the {id} path value (ID or identifier) within the {ws}
// workspace and returns the issue ID; on failure it returns the raw value so
// the engine reports the error.
func (h *handler) issueRef(r *http.Request) string {
	ref := r.PathValue("id")
	ws, err := h.engine.GetWorkspace(r.Context(), &tickets.GetWorkspaceInput{WorkspaceId: r.PathValue("ws")})
	if err != nil {
		return ref
	}
	is, err := h.engine.GetIssue(r.Context(), &tickets.GetIssueInput{IssueId: ref, WorkspaceId: ws.Workspace.WorkspaceId})
	if err != nil {
		return ref
	}
	return is.Issue.IssueId
}

func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}

// writeResult answers JSON requests from the board/inline editors.
func writeResult(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		e := types.AsError(err)
		w.WriteHeader(e.HTTPStatusCode())
		_, _ = w.Write([]byte(`{"error":` + strconv.Quote(e.Message()) + `}`))
		return
	}
	_, _ = w.Write([]byte(`{"ok":true}`))
}
