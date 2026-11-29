package tickets

import (
	"context"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// CreateTeamInput is the input of CreateTeam.
type CreateTeamInput struct {
	WorkspaceId string      `json:"WorkspaceId"`
	Key         string      `json:"Key"`
	Name        string      `json:"Name"`
	Description string      `json:"Description,omitempty"`
	Color       string      `json:"Color,omitempty"`
	MemberIds   []string    `json:"MemberIds,omitempty"`
	Tags        []types.Tag `json:"Tags,omitempty"`
	ClientToken string      `json:"ClientToken,omitempty"`
}

// TeamOutput wraps a team.
type TeamOutput struct {
	Team *Team `json:"Team"`
}

// GetTeamInput is the input of GetTeam and DeleteTeam.
type GetTeamInput struct {
	TeamId string `json:"TeamId"`
}

// UpdateTeamInput is the input of UpdateTeam. Changing Key renumbers
// nothing: existing identifiers keep resolving under the old key.
type UpdateTeamInput struct {
	TeamId         string  `json:"TeamId"`
	Name           *string `json:"Name,omitempty"`
	Description    *string `json:"Description,omitempty"`
	Color          *string `json:"Color,omitempty"`
	DefaultStateId *string `json:"DefaultStateId,omitempty"`
}

// TeamMemberInput is the input of AddTeamMember and RemoveTeamMember.
type TeamMemberInput struct {
	TeamId   string `json:"TeamId"`
	MemberId string `json:"MemberId"`
}

// ListTeamsInput is the input of ListTeams.
type ListTeamsInput struct {
	WorkspaceId string `json:"WorkspaceId"`
	ListInput
}

// ListTeamsOutput is the output of ListTeams.
type ListTeamsOutput struct {
	Teams     []*Team `json:"Teams"`
	NextToken string  `json:"NextToken,omitempty"`
}

// defaultStates are created with every team (Linear's defaults).
var defaultStates = []WorkflowState{
	{Name: "Backlog", Type: StateBacklog, Color: "#bec2c8"},
	{Name: "Todo", Type: StateUnstarted, Color: "#e2e2e2"},
	{Name: "In Progress", Type: StateStarted, Color: "#f2c94c"},
	{Name: "In Review", Type: StateStarted, Color: "#0f783c"},
	{Name: "Done", Type: StateCompleted, Color: "#5e6ad2"},
	{Name: "Canceled", Type: StateCanceled, Color: "#95a2b3"},
	{Name: "Duplicate", Type: StateCanceled, Color: "#95a2b3"},
}

// CreateTeam creates a team with the default workflow states (Backlog,
// Todo, In Progress, In Review, Done, Canceled, Duplicate). New issues
// start in Todo unless DefaultStateId is changed.
func (e *Engine) CreateTeam(ctx context.Context, in *CreateTeamInput) (*TeamOutput, error) {
	if err := validateTeamKey(in.Key); err != nil {
		return nil, err
	}
	if err := validateRequired("name", in.Name, MaxNameLength); err != nil {
		return nil, err
	}
	if err := validateLength("description", in.Description, MaxDescriptionLength); err != nil {
		return nil, err
	}
	if err := validateColor("Color", in.Color); err != nil {
		return nil, err
	}
	if err := ValidateTags(in.Tags); err != nil {
		return nil, err
	}
	var out *Team
	err := e.update(func(w *txn) error {
		ws, err := getWorkspace(w, in.WorkspaceId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, ws.WorkspaceId); err != nil {
			return err
		}
		existing, commit, err := idempotent(w, "CreateTeam", in.ClientToken, in)
		if err != nil {
			return err
		}
		if existing != "" {
			out, err = getTeam(w, existing)
			return err
		}
		members := dedupe(in.MemberIds)
		for _, m := range members {
			if err := requireMember(w, ws.WorkspaceId, m, "MemberIds"); err != nil {
				return err
			}
		}
		act, err := actorID(ctx, w, ws.WorkspaceId)
		if err != nil {
			return err
		}
		if act != "" && indexOf(members, act) < 0 {
			members = append(members, act)
		}
		now := types.NewTimestamp(types.Now())
		t := &Team{
			TeamId: newID("team"), WorkspaceId: ws.WorkspaceId, Key: in.Key, Name: in.Name,
			Description: in.Description, Color: in.Color, MemberIds: members, CreatedAt: now, UpdatedAt: now,
		}
		t.Arn = e.account.ARN(types.ResourceTeam, t.TeamId)
		if err := uniqClaim(w, uniqTeamKey, ws.WorkspaceId, t.Key, t.TeamId, "Team key"); err != nil {
			return err
		}
		for i, ds := range defaultStates {
			s := ds
			s.StateId = newID("st")
			s.TeamId = t.TeamId
			s.Position = float64(i)
			if err := putState(w, &s); err != nil {
				return err
			}
			if s.Type == StateUnstarted && t.DefaultStateId == "" {
				t.DefaultStateId = s.StateId
			}
		}
		if err := kv.PutJSON(w, bTeams, t.TeamId, t); err != nil {
			return err
		}
		if err := idxPut(w, idxWsTeams, ws.WorkspaceId, t.TeamId); err != nil {
			return err
		}
		if err := setTagsTx(w, t.Arn, in.Tags); err != nil {
			return err
		}
		out = t
		if err := w.emit(ws.WorkspaceId, EventResourceTeam, "Created", t.Arn, act, t, nil); err != nil {
			return err
		}
		return commit(t.TeamId)
	})
	if err != nil {
		return nil, err
	}
	return &TeamOutput{Team: out}, nil
}

// GetTeam returns a team.
func (e *Engine) GetTeam(ctx context.Context, in *GetTeamInput) (*TeamOutput, error) {
	var out *Team
	err := e.view(func(r kv.Reader) error {
		var err error
		out, err = getTeam(r, in.TeamId)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &TeamOutput{Team: out}, nil
}

// UpdateTeam changes a team's name, description, color or default state.
func (e *Engine) UpdateTeam(ctx context.Context, in *UpdateTeamInput) (*TeamOutput, error) {
	var out *Team
	err := e.update(func(w *txn) error {
		t, err := getTeam(w, in.TeamId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, t.WorkspaceId); err != nil {
			return err
		}
		changes := map[string]any{}
		if in.Name != nil {
			if err := validateRequired("name", *in.Name, MaxNameLength); err != nil {
				return err
			}
			changed(changes, "Name", t.Name, *in.Name)
			t.Name = *in.Name
		}
		if in.Description != nil {
			if err := validateLength("description", *in.Description, MaxDescriptionLength); err != nil {
				return err
			}
			changed(changes, "Description", t.Description, *in.Description)
			t.Description = *in.Description
		}
		if in.Color != nil {
			if err := validateColor("Color", *in.Color); err != nil {
				return err
			}
			changed(changes, "Color", t.Color, *in.Color)
			t.Color = *in.Color
		}
		if in.DefaultStateId != nil {
			s, err := getState(w, *in.DefaultStateId)
			if err != nil {
				return err
			}
			if s.TeamId != t.TeamId {
				return types.NewValidationError("DefaultStateId %s does not belong to team %s", s.StateId, t.TeamId)
			}
			changed(changes, "DefaultStateId", t.DefaultStateId, s.StateId)
			t.DefaultStateId = s.StateId
		}
		t.UpdatedAt = types.NewTimestamp(types.Now())
		if err := kv.PutJSON(w, bTeams, t.TeamId, t); err != nil {
			return err
		}
		out = t
		act, _ := actorID(ctx, w, t.WorkspaceId)
		return w.emit(t.WorkspaceId, EventResourceTeam, "Updated", t.Arn, act, t, changes)
	})
	if err != nil {
		return nil, err
	}
	return &TeamOutput{Team: out}, nil
}

// DeleteTeam deletes a team with its workflow states, cycles and
// team-scoped labels. The team must have no issues (ConflictException).
func (e *Engine) DeleteTeam(ctx context.Context, in *GetTeamInput) error {
	return e.update(func(w *txn) error {
		t, err := getTeam(w, in.TeamId)
		if err != nil {
			return err
		}
		if err := requireAdmin(ctx, w, t.WorkspaceId); err != nil {
			return err
		}
		n, err := idxCount(w, idxTeamIssues, t.TeamId)
		if err != nil {
			return err
		}
		if n > 0 {
			return types.NewConflict("Team %s still has %d issues; delete or move them first", t.Key, n)
		}
		states, err := idxList(w, idxTeamStates, t.TeamId)
		if err != nil {
			return err
		}
		for _, id := range states {
			s, err := getState(w, id)
			if err != nil {
				continue
			}
			if err := deleteStateTx(w, s); err != nil {
				return err
			}
		}
		cycles, err := loadAll[Cycle](w, bCycles, idxTeamCycles, t.TeamId, "Cycle")
		if err != nil {
			return err
		}
		for _, c := range cycles {
			if err := deleteCycleTx(w, c); err != nil {
				return err
			}
		}
		labels, err := loadAll[Label](w, bLabels, idxWsLabels, t.WorkspaceId, "Label")
		if err != nil {
			return err
		}
		for _, l := range labels {
			if l.TeamId == t.TeamId {
				if err := deleteLabelTx(w, l); err != nil {
					return err
				}
			}
		}
		projects, err := loadAll[Project](w, bProjects, idxWsProjects, t.WorkspaceId, "Project")
		if err != nil {
			return err
		}
		for _, p := range projects {
			if i := indexOf(p.TeamIds, t.TeamId); i >= 0 {
				p.TeamIds = append(p.TeamIds[:i], p.TeamIds[i+1:]...)
				if err := kv.PutJSON(w, bProjects, p.ProjectId, p); err != nil {
					return err
				}
			}
		}
		if err := uniqRelease(w, uniqTeamKey, t.WorkspaceId, t.Key); err != nil {
			return err
		}
		if err := idxDelete(w, idxWsTeams, t.WorkspaceId, t.TeamId); err != nil {
			return err
		}
		if err := deleteTagsTx(w, t.Arn); err != nil {
			return err
		}
		act, _ := actorID(ctx, w, t.WorkspaceId)
		if err := w.emit(t.WorkspaceId, EventResourceTeam, "Deleted", t.Arn, act, t, nil); err != nil {
			return err
		}
		return w.Delete(bTeams, t.TeamId)
	})
}

// ListTeams lists the teams of a workspace sorted by key.
func (e *Engine) ListTeams(ctx context.Context, in *ListTeamsInput) (*ListTeamsOutput, error) {
	var all []*Team
	err := e.view(func(r kv.Reader) error {
		if _, err := getWorkspace(r, in.WorkspaceId); err != nil {
			return err
		}
		var err error
		all, err = loadAll[Team](r, bTeams, idxWsTeams, in.WorkspaceId, "Team")
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Key < all[j].Key })
	page, next, err := types.Paginate(all, in.NextToken, in.MaxResults)
	if err != nil {
		return nil, err
	}
	return &ListTeamsOutput{Teams: page, NextToken: next}, nil
}

// AddTeamMember adds a workspace member to a team.
func (e *Engine) AddTeamMember(ctx context.Context, in *TeamMemberInput) (*TeamOutput, error) {
	return e.changeTeamMember(ctx, in, true)
}

// RemoveTeamMember removes a member from a team.
func (e *Engine) RemoveTeamMember(ctx context.Context, in *TeamMemberInput) (*TeamOutput, error) {
	return e.changeTeamMember(ctx, in, false)
}

func (e *Engine) changeTeamMember(ctx context.Context, in *TeamMemberInput, add bool) (*TeamOutput, error) {
	var out *Team
	err := e.update(func(w *txn) error {
		t, err := getTeam(w, in.TeamId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, t.WorkspaceId); err != nil {
			return err
		}
		idx := indexOf(t.MemberIds, in.MemberId)
		before := append([]string{}, t.MemberIds...)
		switch {
		case add && idx < 0:
			if err := requireMember(w, t.WorkspaceId, in.MemberId, "MemberId"); err != nil {
				return err
			}
			t.MemberIds = append(t.MemberIds, in.MemberId)
		case !add && idx >= 0:
			t.MemberIds = append(t.MemberIds[:idx], t.MemberIds[idx+1:]...)
		case !add:
			return types.NewNotFound("Team member", in.MemberId)
		default:
			out = t
			return nil
		}
		t.UpdatedAt = types.NewTimestamp(types.Now())
		if err := kv.PutJSON(w, bTeams, t.TeamId, t); err != nil {
			return err
		}
		out = t
		act, _ := actorID(ctx, w, t.WorkspaceId)
		return w.emit(t.WorkspaceId, EventResourceTeam, "Updated", t.Arn, act, t, map[string]any{"MemberIds": before})
	})
	if err != nil {
		return nil, err
	}
	return &TeamOutput{Team: out}, nil
}
