package ui

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

func (h *handler) projects(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "projects")
	if app == nil {
		return
	}
	h.render(w, "projects.html", newPage(r, "Projects", "", app, app.Projects))
}

func (h *handler) createProject(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "projects")
	if app == nil {
		return
	}
	_ = r.ParseForm()
	out, err := h.engine.CreateProject(h.ctx(r), &tickets.CreateProjectInput{
		WorkspaceId: app.Workspace.WorkspaceId, Name: strings.TrimSpace(r.FormValue("Name")),
		Description: r.FormValue("Description"), State: r.FormValue("State"), LeadId: r.FormValue("LeadId"),
		TeamIds: r.Form["TeamIds"], StartDate: r.FormValue("StartDate"), TargetDate: r.FormValue("TargetDate"),
		Color: r.FormValue("Color"),
	})
	if err != nil {
		done(w, r, app.Base+"/projects", err, "")
		return
	}
	redirect(w, r, app.Base+"/project/"+out.Project.ProjectId, "success", "Project created")
}

type projectView struct {
	Project    *tickets.Project
	Milestones []milestoneView
	Issues     *issuesView
}

type milestoneView struct {
	*tickets.Milestone
	Total, Completed int
}

func (h *handler) project(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "projects")
	if app == nil {
		return
	}
	ctx := h.ctx(r)
	out, err := h.engine.GetProject(ctx, &tickets.GetProjectInput{ProjectId: r.PathValue("id")})
	if err != nil || out.Project.WorkspaceId != app.Workspace.WorkspaceId {
		redirect(w, r, app.Base+"/projects", "error", "Project not found")
		return
	}
	v := &projectView{Project: out.Project}
	app.NewIssue.ProjectId = out.Project.ProjectId
	q := r.URL.Query()
	v.Issues = h.buildIssuesView(r, app, q, &tickets.IssueFilter{ProjectId: out.Project.ProjectId})
	if ms, err := h.engine.ListProjectMilestones(ctx, &tickets.ListProjectMilestonesInput{ProjectId: out.Project.ProjectId}); err == nil {
		for _, m := range ms.ProjectMilestones {
			mv := milestoneView{Milestone: m}
			for _, g := range v.Issues.Groups {
				for _, is := range g.Issues {
					if is.MilestoneId == m.MilestoneId && is.StateType != tickets.StateCanceled {
						mv.Total++
						if is.StateType == tickets.StateCompleted {
							mv.Completed++
						}
					}
				}
			}
			v.Milestones = append(v.Milestones, mv)
		}
	}
	h.render(w, "project.html", newPage(r, out.Project.Name, "", app, v))
}

func (h *handler) updateProject(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	in := &tickets.UpdateProjectInput{
		ProjectId: r.PathValue("id"), Name: formOpt(r, "Name"), State: formOpt(r, "State"), LeadId: formOpt(r, "LeadId"),
		StartDate: formOpt(r, "StartDate"), TargetDate: formOpt(r, "TargetDate"), Color: formOpt(r, "Color"),
	}
	if _, ok := r.PostForm["Description"]; ok {
		d := r.PostFormValue("Description")
		in.Description = &d
	}
	if _, ok := r.PostForm["TeamsSubmitted"]; ok {
		teams := r.PostForm["TeamIds"]
		if teams == nil {
			teams = []string{}
		}
		in.TeamIds = &teams
	}
	_, err := h.engine.UpdateProject(h.ctx(r), in)
	done(w, r, "/w/"+r.PathValue("ws")+"/project/"+r.PathValue("id"), err, "")
}

func (h *handler) deleteProject(w http.ResponseWriter, r *http.Request) {
	err := h.engine.DeleteProject(h.ctx(r), &tickets.GetProjectInput{ProjectId: r.PathValue("id")})
	if err != nil {
		done(w, r, "/w/"+r.PathValue("ws")+"/project/"+r.PathValue("id"), err, "")
		return
	}
	redirect(w, r, "/w/"+r.PathValue("ws")+"/projects", "success", "Project deleted")
}

func (h *handler) createMilestone(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	_, err := h.engine.CreateProjectMilestone(h.ctx(r), &tickets.CreateProjectMilestoneInput{
		ProjectId: r.PathValue("id"), Name: strings.TrimSpace(r.FormValue("Name")), TargetDate: r.FormValue("TargetDate"),
	})
	done(w, r, "/w/"+r.PathValue("ws")+"/project/"+r.PathValue("id"), err, "")
}

func (h *handler) deleteMilestone(w http.ResponseWriter, r *http.Request) {
	err := h.engine.DeleteProjectMilestone(h.ctx(r), &tickets.DeleteProjectMilestoneInput{MilestoneId: r.PathValue("mid")})
	done(w, r, "/w/"+r.PathValue("ws")+"/project/"+r.PathValue("id"), err, "Milestone deleted")
}

type cyclesView struct {
	Team      *tickets.Team
	Cycles    []*tickets.Cycle
	NextStart string
	NextEnd   string
}

func (h *handler) cycles(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "cycles")
	if app == nil {
		return
	}
	t := app.teamByKey(r.PathValue("team"))
	if t == nil {
		redirect(w, r, app.Base+"/issues", "error", "Team not found")
		return
	}
	app.TeamKey = t.Key
	v := &cyclesView{Team: t}
	out, err := h.engine.ListCycles(h.ctx(r), &tickets.ListCyclesInput{TeamId: t.TeamId, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}})
	start := time.Now()
	if err == nil {
		v.Cycles = out.Cycles
		for _, c := range out.Cycles {
			if c.CompletedAt == nil && c.EndsAt.After(start) {
				start = c.EndsAt.Time
			}
		}
	}
	v.NextStart = start.Local().Format(time.DateOnly)
	v.NextEnd = start.AddDate(0, 0, 14).Local().Format(time.DateOnly)
	h.render(w, "cycles.html", newPage(r, t.Name+" cycles", "", app, v))
}

func (h *handler) createCycle(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "cycles")
	if app == nil {
		return
	}
	t := app.teamByKey(r.PathValue("team"))
	path := app.Base + "/team/" + r.PathValue("team") + "/cycles"
	if t == nil {
		redirect(w, r, path, "error", "Team not found")
		return
	}
	_ = r.ParseForm()
	starts, err1 := time.ParseInLocation(time.DateOnly, r.FormValue("StartsAt"), time.Local)
	ends, err2 := time.ParseInLocation(time.DateOnly, r.FormValue("EndsAt"), time.Local)
	if err1 != nil || err2 != nil {
		redirect(w, r, path, "error", "Start and end dates are required")
		return
	}
	_, err := h.engine.CreateCycle(h.ctx(r), &tickets.CreateCycleInput{
		TeamId: t.TeamId, Name: strings.TrimSpace(r.FormValue("Name")),
		StartsAt: types.NewTimestamp(starts), EndsAt: types.NewTimestamp(ends),
	})
	done(w, r, path, err, "Cycle created")
}

type cycleView struct {
	Cycle  *tickets.Cycle
	Team   *tickets.Team
	Issues *issuesView
	Next   []*tickets.Cycle
}

func (h *handler) cycle(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "cycles")
	if app == nil {
		return
	}
	ctx := h.ctx(r)
	out, err := h.engine.GetCycle(ctx, &tickets.GetCycleInput{CycleId: r.PathValue("id")})
	if err != nil || out.Cycle.WorkspaceId != app.Workspace.WorkspaceId {
		redirect(w, r, app.Base+"/issues", "error", "Cycle not found")
		return
	}
	c := out.Cycle
	v := &cycleView{Cycle: c, Team: app.TeamByID[c.TeamId]}
	q := r.URL.Query()
	if v.Team != nil {
		q.Set("team", v.Team.Key)
	}
	v.Issues = h.buildIssuesView(r, app, q, &tickets.IssueFilter{CycleId: c.CycleId})
	app.NewIssue.CycleId = c.CycleId
	if others, err := h.engine.ListCycles(ctx, &tickets.ListCyclesInput{TeamId: c.TeamId, ListInput: tickets.ListInput{MaxResults: types.MaxMaxResults}}); err == nil {
		for _, o := range others.Cycles {
			if o.CycleId != c.CycleId && o.CompletedAt == nil {
				v.Next = append(v.Next, o)
			}
		}
	}
	app.Section = "cycles"
	name := c.Name
	if name == "" {
		name = "Cycle"
	}
	h.render(w, "cycle.html", newPage(r, name, "", app, v))
}

func (h *handler) completeCycle(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	out, err := h.engine.CompleteCycle(h.ctx(r), &tickets.CompleteCycleInput{CycleId: r.PathValue("id"), RolloverCycleId: r.FormValue("RolloverCycleId")})
	msg := ""
	if err == nil {
		msg = "Cycle completed"
		if n := len(out.RolledOverIssueIds); n > 0 {
			msg += ", " + itoa(n) + " unfinished issue(s) moved"
		}
	}
	done(w, r, "/w/"+r.PathValue("ws")+"/cycle/"+r.PathValue("id"), err, msg)
}

func (h *handler) deleteCycle(w http.ResponseWriter, r *http.Request) {
	ctx := h.ctx(r)
	c, err := h.engine.GetCycle(ctx, &tickets.GetCycleInput{CycleId: r.PathValue("id")})
	if err != nil {
		done(w, r, "/w/"+r.PathValue("ws")+"/issues", err, "")
		return
	}
	err = h.engine.DeleteCycle(ctx, &tickets.GetCycleInput{CycleId: r.PathValue("id")})
	path := "/w/" + r.PathValue("ws") + "/issues"
	if t, terr := h.engine.GetTeam(ctx, &tickets.GetTeamInput{TeamId: c.Cycle.TeamId}); terr == nil {
		path = "/w/" + r.PathValue("ws") + "/team/" + t.Team.Key + "/cycles"
	}
	done(w, r, path, err, "Cycle deleted")
}

func itoa(n int) string { return strconv.Itoa(n) }
