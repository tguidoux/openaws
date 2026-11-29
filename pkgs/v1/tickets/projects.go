package tickets

import (
	"context"
	"math"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// CreateProjectInput is the input of CreateProject.
type CreateProjectInput struct {
	WorkspaceId string      `json:"WorkspaceId"`
	Name        string      `json:"Name"`
	Description string      `json:"Description,omitempty"`
	State       string      `json:"State,omitempty"`
	TeamIds     []string    `json:"TeamIds,omitempty"`
	LeadId      string      `json:"LeadId,omitempty"`
	MemberIds   []string    `json:"MemberIds,omitempty"`
	Color       string      `json:"Color,omitempty"`
	StartDate   string      `json:"StartDate,omitempty"`
	TargetDate  string      `json:"TargetDate,omitempty"`
	Tags        []types.Tag `json:"Tags,omitempty"`
	ClientToken string      `json:"ClientToken,omitempty"`
}

// ProjectOutput wraps a project.
type ProjectOutput struct {
	Project *Project `json:"Project"`
}

// GetProjectInput is the input of GetProject and DeleteProject.
type GetProjectInput struct {
	ProjectId string `json:"ProjectId"`
}

// UpdateProjectInput is the input of UpdateProject.
type UpdateProjectInput struct {
	ProjectId   string    `json:"ProjectId"`
	Name        *string   `json:"Name,omitempty"`
	Description *string   `json:"Description,omitempty"`
	State       *string   `json:"State,omitempty"`
	TeamIds     *[]string `json:"TeamIds,omitempty"`
	LeadId      *string   `json:"LeadId,omitempty"`
	MemberIds   *[]string `json:"MemberIds,omitempty"`
	Color       *string   `json:"Color,omitempty"`
	StartDate   *string   `json:"StartDate,omitempty"`
	TargetDate  *string   `json:"TargetDate,omitempty"`
}

// ListProjectsInput is the input of ListProjects.
type ListProjectsInput struct {
	WorkspaceId string   `json:"WorkspaceId"`
	TeamId      string   `json:"TeamId,omitempty"`
	States      []string `json:"States,omitempty"`
	ListInput
}

// ListProjectsOutput is the output of ListProjects.
type ListProjectsOutput struct {
	Projects  []*Project `json:"Projects"`
	NextToken string     `json:"NextToken,omitempty"`
}

// CreateProjectMilestoneInput is the input of CreateProjectMilestone.
type CreateProjectMilestoneInput struct {
	ProjectId   string   `json:"ProjectId"`
	Name        string   `json:"Name"`
	Description string   `json:"Description,omitempty"`
	TargetDate  string   `json:"TargetDate,omitempty"`
	SortOrder   *float64 `json:"SortOrder,omitempty"`
}

// ProjectMilestoneOutput wraps a milestone.
type ProjectMilestoneOutput struct {
	ProjectMilestone *Milestone `json:"ProjectMilestone"`
}

// UpdateProjectMilestoneInput is the input of UpdateProjectMilestone.
type UpdateProjectMilestoneInput struct {
	MilestoneId string   `json:"MilestoneId"`
	Name        *string  `json:"Name,omitempty"`
	Description *string  `json:"Description,omitempty"`
	TargetDate  *string  `json:"TargetDate,omitempty"`
	SortOrder   *float64 `json:"SortOrder,omitempty"`
}

// DeleteProjectMilestoneInput is the input of DeleteProjectMilestone.
type DeleteProjectMilestoneInput struct {
	MilestoneId string `json:"MilestoneId"`
}

// ListProjectMilestonesInput is the input of ListProjectMilestones.
type ListProjectMilestonesInput struct {
	ProjectId string `json:"ProjectId"`
}

// ListProjectMilestonesOutput is the output of ListProjectMilestones.
type ListProjectMilestonesOutput struct {
	ProjectMilestones []*Milestone `json:"ProjectMilestones"`
}

var projectStates = []string{ProjectPlanned, ProjectStarted, ProjectPaused, ProjectCompleted, ProjectCanceled}

// progressOf summarizes the issues indexed under name/scope.
func progressOf(r kv.Reader, name, scope string) (*Progress, error) {
	ids, err := idxList(r, name, scope)
	if err != nil {
		return nil, err
	}
	p := &Progress{}
	for _, id := range ids {
		is, err := getIssueByID(r, id)
		if err != nil || is.ArchivedAt != nil {
			continue
		}
		est := 0
		if is.Estimate != nil {
			est = *is.Estimate
		}
		switch is.StateType {
		case StateCanceled:
			p.Canceled++
			continue
		case StateCompleted:
			p.Completed++
			p.ScopeDone += est
		case StateStarted:
			p.Started++
		}
		p.Total++
		p.Scope += est
	}
	if p.Total > 0 {
		p.Percent = math.Round(float64(p.Completed)*1000/float64(p.Total)) / 10
	}
	return p, nil
}

func (w *txn) checkProjectRefs(wsID string, teams []string, lead string, members []string) error {
	for _, id := range teams {
		t, err := getTeam(w, id)
		if err != nil || t.WorkspaceId != wsID {
			return types.NewValidationError("Team %s does not exist in workspace %s", id, wsID)
		}
	}
	if lead != "" {
		if err := requireMember(w, wsID, lead, "LeadId"); err != nil {
			return err
		}
	}
	for _, m := range members {
		if err := requireMember(w, wsID, m, "MemberIds"); err != nil {
			return err
		}
	}
	return nil
}

func validateProjectFields(name, description, color, start, target string) error {
	if err := validateRequired("name", name, MaxNameLength); err != nil {
		return err
	}
	if err := validateLength("description", description, MaxDescriptionLength); err != nil {
		return err
	}
	if err := validateColor("Color", color); err != nil {
		return err
	}
	if err := validateDate("StartDate", start); err != nil {
		return err
	}
	if err := validateDate("TargetDate", target); err != nil {
		return err
	}
	if start != "" && target != "" && target < start {
		return types.NewValidationError("TargetDate %s is before StartDate %s", target, start)
	}
	return nil
}

// setProjectState maintains CompletedAt / CanceledAt.
func setProjectState(p *Project, state string) {
	now := types.NewTimestamp(types.Now())
	p.State = state
	p.CompletedAt, p.CanceledAt = nil, nil
	switch state {
	case ProjectCompleted:
		p.CompletedAt = now
	case ProjectCanceled:
		p.CanceledAt = now
	}
}

// CreateProject creates a project.
func (e *Engine) CreateProject(ctx context.Context, in *CreateProjectInput) (*ProjectOutput, error) {
	if in.State == "" {
		in.State = ProjectPlanned
	}
	if err := validateEnum("state", in.State, projectStates); err != nil {
		return nil, err
	}
	if err := validateProjectFields(in.Name, in.Description, in.Color, in.StartDate, in.TargetDate); err != nil {
		return nil, err
	}
	if err := ValidateTags(in.Tags); err != nil {
		return nil, err
	}
	var out *Project
	err := e.update(func(w *txn) error {
		ws, err := getWorkspace(w, in.WorkspaceId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, ws.WorkspaceId); err != nil {
			return err
		}
		existing, commit, err := idempotent(w, "CreateProject", in.ClientToken, in)
		if err != nil {
			return err
		}
		if existing != "" {
			out, err = getProject(w, existing)
			return err
		}
		teams, members := dedupe(in.TeamIds), dedupe(in.MemberIds)
		if err := w.checkProjectRefs(ws.WorkspaceId, teams, in.LeadId, members); err != nil {
			return err
		}
		now := types.NewTimestamp(types.Now())
		p := &Project{
			ProjectId: newID("prj"), WorkspaceId: ws.WorkspaceId, TeamIds: teams, Name: in.Name,
			Description: in.Description, LeadId: in.LeadId, MemberIds: members, Color: in.Color,
			StartDate: in.StartDate, TargetDate: in.TargetDate, CreatedAt: now, UpdatedAt: now,
		}
		setProjectState(p, in.State)
		p.Arn = e.account.ARN(types.ResourceProject, p.ProjectId)
		if err := kv.PutJSON(w, bProjects, p.ProjectId, p); err != nil {
			return err
		}
		if err := idxPut(w, idxWsProjects, ws.WorkspaceId, p.ProjectId); err != nil {
			return err
		}
		if err := setTagsTx(w, p.Arn, in.Tags); err != nil {
			return err
		}
		p.Progress = &Progress{}
		out = p
		act, _ := actorID(ctx, w, ws.WorkspaceId)
		if err := w.emit(ws.WorkspaceId, EventResourceProject, "Created", p.Arn, act, p, nil); err != nil {
			return err
		}
		return commit(p.ProjectId)
	})
	if err != nil {
		return nil, err
	}
	return &ProjectOutput{Project: out}, nil
}

// GetProject returns a project with its progress.
func (e *Engine) GetProject(ctx context.Context, in *GetProjectInput) (*ProjectOutput, error) {
	var out *Project
	err := e.view(func(r kv.Reader) error {
		p, err := getProject(r, in.ProjectId)
		if err != nil {
			return err
		}
		p.Progress, err = progressOf(r, idxProjectIssues, p.ProjectId)
		out = p
		return err
	})
	if err != nil {
		return nil, err
	}
	return &ProjectOutput{Project: out}, nil
}

// UpdateProject changes a project.
func (e *Engine) UpdateProject(ctx context.Context, in *UpdateProjectInput) (*ProjectOutput, error) {
	var out *Project
	err := e.update(func(w *txn) error {
		p, err := getProject(w, in.ProjectId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, p.WorkspaceId); err != nil {
			return err
		}
		old := *p
		if in.Name != nil {
			p.Name = *in.Name
		}
		if in.Description != nil {
			p.Description = *in.Description
		}
		if in.Color != nil {
			p.Color = *in.Color
		}
		if in.StartDate != nil {
			p.StartDate = *in.StartDate
		}
		if in.TargetDate != nil {
			p.TargetDate = *in.TargetDate
		}
		if err := validateProjectFields(p.Name, p.Description, p.Color, p.StartDate, p.TargetDate); err != nil {
			return err
		}
		if in.TeamIds != nil {
			p.TeamIds = dedupe(*in.TeamIds)
		}
		if in.MemberIds != nil {
			p.MemberIds = dedupe(*in.MemberIds)
		}
		if in.LeadId != nil {
			p.LeadId = *in.LeadId
		}
		if err := w.checkProjectRefs(p.WorkspaceId, p.TeamIds, p.LeadId, p.MemberIds); err != nil {
			return err
		}
		if in.State != nil && *in.State != p.State {
			if err := validateEnum("state", *in.State, projectStates); err != nil {
				return err
			}
			setProjectState(p, *in.State)
		}
		p.UpdatedAt = types.NewTimestamp(types.Now())
		if err := kv.PutJSON(w, bProjects, p.ProjectId, p); err != nil {
			return err
		}
		changes := map[string]any{}
		changed(changes, "Name", old.Name, p.Name)
		changed(changes, "Description", old.Description, p.Description)
		changed(changes, "State", old.State, p.State)
		changed(changes, "LeadId", old.LeadId, p.LeadId)
		changed(changes, "Color", old.Color, p.Color)
		changed(changes, "StartDate", old.StartDate, p.StartDate)
		changed(changes, "TargetDate", old.TargetDate, p.TargetDate)
		if in.TeamIds != nil {
			changes["TeamIds"] = old.TeamIds
		}
		if in.MemberIds != nil {
			changes["MemberIds"] = old.MemberIds
		}
		p.Progress, err = progressOf(w, idxProjectIssues, p.ProjectId)
		if err != nil {
			return err
		}
		out = p
		act, _ := actorID(ctx, w, p.WorkspaceId)
		return w.emit(p.WorkspaceId, EventResourceProject, "Updated", p.Arn, act, p, changes)
	})
	if err != nil {
		return nil, err
	}
	return &ProjectOutput{Project: out}, nil
}

// DeleteProject deletes a project and its milestones; its issues are
// removed from the project (not deleted).
func (e *Engine) DeleteProject(ctx context.Context, in *GetProjectInput) error {
	return e.update(func(w *txn) error {
		p, err := getProject(w, in.ProjectId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, p.WorkspaceId); err != nil {
			return err
		}
		act, _ := actorID(ctx, w, p.WorkspaceId)
		issues, err := idxList(w, idxProjectIssues, p.ProjectId)
		if err != nil {
			return err
		}
		empty := ""
		for _, id := range issues {
			is, err := getIssueByID(w, id)
			if err != nil {
				continue
			}
			if _, err := w.applyIssueUpdate(ctx, is, &UpdateIssueInput{ProjectId: &empty, MilestoneId: &empty}, act); err != nil {
				return err
			}
		}
		miles, err := idxList(w, idxProjectMiles, p.ProjectId)
		if err != nil {
			return err
		}
		for _, id := range miles {
			if err := idxDelete(w, idxProjectMiles, p.ProjectId, id); err != nil {
				return err
			}
			if err := w.Delete(bMilestones, id); err != nil {
				return err
			}
		}
		if err := idxDelete(w, idxWsProjects, p.WorkspaceId, p.ProjectId); err != nil {
			return err
		}
		if err := deleteTagsTx(w, p.Arn); err != nil {
			return err
		}
		if err := w.emit(p.WorkspaceId, EventResourceProject, "Deleted", p.Arn, act, p, nil); err != nil {
			return err
		}
		return w.Delete(bProjects, p.ProjectId)
	})
}

// ListProjects lists projects (with progress) sorted by target date, then name.
func (e *Engine) ListProjects(ctx context.Context, in *ListProjectsInput) (*ListProjectsOutput, error) {
	for _, s := range in.States {
		if err := validateEnum("states", s, projectStates); err != nil {
			return nil, err
		}
	}
	var all []*Project
	err := e.view(func(r kv.Reader) error {
		if _, err := getWorkspace(r, in.WorkspaceId); err != nil {
			return err
		}
		projects, err := loadAll[Project](r, bProjects, idxWsProjects, in.WorkspaceId, "Project")
		if err != nil {
			return err
		}
		for _, p := range projects {
			if in.TeamId != "" && indexOf(p.TeamIds, in.TeamId) < 0 {
				continue
			}
			if len(in.States) > 0 && indexOf(in.States, p.State) < 0 {
				continue
			}
			if p.Progress, err = progressOf(r, idxProjectIssues, p.ProjectId); err != nil {
				return err
			}
			all = append(all, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		if a.TargetDate != b.TargetDate {
			if a.TargetDate == "" || b.TargetDate == "" {
				return b.TargetDate == ""
			}
			return a.TargetDate < b.TargetDate
		}
		return lower(a.Name) < lower(b.Name)
	})
	page, next, err := types.Paginate(all, in.NextToken, in.MaxResults)
	if err != nil {
		return nil, err
	}
	return &ListProjectsOutput{Projects: page, NextToken: next}, nil
}

// CreateProjectMilestone adds a milestone to a project.
func (e *Engine) CreateProjectMilestone(ctx context.Context, in *CreateProjectMilestoneInput) (*ProjectMilestoneOutput, error) {
	if err := validateRequired("name", in.Name, MaxNameLength); err != nil {
		return nil, err
	}
	if err := validateDate("TargetDate", in.TargetDate); err != nil {
		return nil, err
	}
	var out *Milestone
	err := e.update(func(w *txn) error {
		p, err := getProject(w, in.ProjectId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, p.WorkspaceId); err != nil {
			return err
		}
		n, err := idxCount(w, idxProjectMiles, p.ProjectId)
		if err != nil {
			return err
		}
		m := &Milestone{
			MilestoneId: newID("ms"), ProjectId: p.ProjectId, Name: in.Name, Description: in.Description,
			TargetDate: in.TargetDate, SortOrder: float64(n), CreatedAt: types.NewTimestamp(types.Now()),
		}
		if in.SortOrder != nil {
			m.SortOrder = *in.SortOrder
		}
		if err := kv.PutJSON(w, bMilestones, m.MilestoneId, m); err != nil {
			return err
		}
		if err := idxPut(w, idxProjectMiles, p.ProjectId, m.MilestoneId); err != nil {
			return err
		}
		out = m
		act, _ := actorID(ctx, w, p.WorkspaceId)
		return w.emit(p.WorkspaceId, EventResourceMilestone, "Created", p.Arn, act, m, nil)
	})
	if err != nil {
		return nil, err
	}
	return &ProjectMilestoneOutput{ProjectMilestone: out}, nil
}

// UpdateProjectMilestone changes a milestone.
func (e *Engine) UpdateProjectMilestone(ctx context.Context, in *UpdateProjectMilestoneInput) (*ProjectMilestoneOutput, error) {
	var out *Milestone
	err := e.update(func(w *txn) error {
		m, err := getMilestone(w, in.MilestoneId)
		if err != nil {
			return err
		}
		p, err := getProject(w, m.ProjectId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, p.WorkspaceId); err != nil {
			return err
		}
		old := *m
		if in.Name != nil {
			if err := validateRequired("name", *in.Name, MaxNameLength); err != nil {
				return err
			}
			m.Name = *in.Name
		}
		if in.Description != nil {
			m.Description = *in.Description
		}
		if in.TargetDate != nil {
			if err := validateDate("TargetDate", *in.TargetDate); err != nil {
				return err
			}
			m.TargetDate = *in.TargetDate
		}
		if in.SortOrder != nil {
			m.SortOrder = *in.SortOrder
		}
		if err := kv.PutJSON(w, bMilestones, m.MilestoneId, m); err != nil {
			return err
		}
		changes := map[string]any{}
		changed(changes, "Name", old.Name, m.Name)
		changed(changes, "Description", old.Description, m.Description)
		changed(changes, "TargetDate", old.TargetDate, m.TargetDate)
		changed(changes, "SortOrder", old.SortOrder, m.SortOrder)
		out = m
		act, _ := actorID(ctx, w, p.WorkspaceId)
		return w.emit(p.WorkspaceId, EventResourceMilestone, "Updated", p.Arn, act, m, changes)
	})
	if err != nil {
		return nil, err
	}
	return &ProjectMilestoneOutput{ProjectMilestone: out}, nil
}

// DeleteProjectMilestone deletes a milestone; its issues stay in the project.
func (e *Engine) DeleteProjectMilestone(ctx context.Context, in *DeleteProjectMilestoneInput) error {
	return e.update(func(w *txn) error {
		m, err := getMilestone(w, in.MilestoneId)
		if err != nil {
			return err
		}
		p, err := getProject(w, m.ProjectId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, p.WorkspaceId); err != nil {
			return err
		}
		act, _ := actorID(ctx, w, p.WorkspaceId)
		issues, err := idxList(w, idxMilestoneIssues, m.MilestoneId)
		if err != nil {
			return err
		}
		empty := ""
		for _, id := range issues {
			is, err := getIssueByID(w, id)
			if err != nil {
				continue
			}
			if _, err := w.applyIssueUpdate(ctx, is, &UpdateIssueInput{MilestoneId: &empty}, act); err != nil {
				return err
			}
		}
		if err := idxDelete(w, idxProjectMiles, p.ProjectId, m.MilestoneId); err != nil {
			return err
		}
		if err := w.emit(p.WorkspaceId, EventResourceMilestone, "Deleted", p.Arn, act, m, nil); err != nil {
			return err
		}
		return w.Delete(bMilestones, m.MilestoneId)
	})
}

// ListProjectMilestones lists a project's milestones in order.
func (e *Engine) ListProjectMilestones(ctx context.Context, in *ListProjectMilestonesInput) (*ListProjectMilestonesOutput, error) {
	var out []*Milestone
	err := e.view(func(r kv.Reader) error {
		if _, err := getProject(r, in.ProjectId); err != nil {
			return err
		}
		var err error
		out, err = loadAll[Milestone](r, bMilestones, idxProjectMiles, in.ProjectId, "ProjectMilestone")
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SortOrder < out[j].SortOrder })
	return &ListProjectMilestonesOutput{ProjectMilestones: out}, nil
}
