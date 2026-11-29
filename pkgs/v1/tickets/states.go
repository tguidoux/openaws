package tickets

import (
	"context"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// CreateWorkflowStateInput is the input of CreateWorkflowState.
type CreateWorkflowStateInput struct {
	TeamId      string   `json:"TeamId"`
	Name        string   `json:"Name"`
	Type        string   `json:"Type"`
	Color       string   `json:"Color,omitempty"`
	Description string   `json:"Description,omitempty"`
	Position    *float64 `json:"Position,omitempty"`
}

// WorkflowStateOutput wraps a workflow state.
type WorkflowStateOutput struct {
	WorkflowState *WorkflowState `json:"WorkflowState"`
}

// UpdateWorkflowStateInput is the input of UpdateWorkflowState. The Type of
// a state cannot change.
type UpdateWorkflowStateInput struct {
	StateId     string   `json:"StateId"`
	Name        *string  `json:"Name,omitempty"`
	Color       *string  `json:"Color,omitempty"`
	Description *string  `json:"Description,omitempty"`
	Position    *float64 `json:"Position,omitempty"`
}

// DeleteWorkflowStateInput is the input of DeleteWorkflowState.
type DeleteWorkflowStateInput struct {
	StateId string `json:"StateId"`
}

// ListWorkflowStatesInput is the input of ListWorkflowStates.
type ListWorkflowStatesInput struct {
	TeamId string `json:"TeamId"`
}

// ListWorkflowStatesOutput is the output of ListWorkflowStates (not paginated).
type ListWorkflowStatesOutput struct {
	WorkflowStates []*WorkflowState `json:"WorkflowStates"`
}

func putState(w *txn, s *WorkflowState) error {
	if err := uniqClaim(w, uniqStateName, s.TeamId, lower(s.Name), s.StateId, "Workflow state name"); err != nil {
		return err
	}
	if err := kv.PutJSON(w, bStates, s.StateId, s); err != nil {
		return err
	}
	return idxPut(w, idxTeamStates, s.TeamId, s.StateId)
}

func deleteStateTx(w *txn, s *WorkflowState) error {
	if err := uniqRelease(w, uniqStateName, s.TeamId, lower(s.Name)); err != nil {
		return err
	}
	if err := idxDelete(w, idxTeamStates, s.TeamId, s.StateId); err != nil {
		return err
	}
	return w.Delete(bStates, s.StateId)
}

func teamStates(r kv.Reader, teamID string) ([]*WorkflowState, error) {
	states, err := loadAll[WorkflowState](r, bStates, idxTeamStates, teamID, "WorkflowState")
	if err != nil {
		return nil, err
	}
	sortStates(states)
	return states, nil
}

// sortStates orders states by type (board order) then position.
func sortStates(states []*WorkflowState) {
	rank := map[string]int{}
	for i, t := range StateTypes {
		rank[t] = i
	}
	sort.SliceStable(states, func(i, j int) bool {
		if rank[states[i].Type] != rank[states[j].Type] {
			return rank[states[i].Type] < rank[states[j].Type]
		}
		return states[i].Position < states[j].Position
	})
}

// CreateWorkflowState adds a status to a team's workflow.
func (e *Engine) CreateWorkflowState(ctx context.Context, in *CreateWorkflowStateInput) (*WorkflowStateOutput, error) {
	if err := validateRequired("name", in.Name, MaxNameLength); err != nil {
		return nil, err
	}
	if err := validateEnum("type", in.Type, StateTypes); err != nil {
		return nil, err
	}
	if in.Color == "" {
		in.Color = "#95a2b3"
	}
	if err := validateColor("Color", in.Color); err != nil {
		return nil, err
	}
	var out *WorkflowState
	err := e.update(func(w *txn) error {
		t, err := getTeam(w, in.TeamId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, t.WorkspaceId); err != nil {
			return err
		}
		existing, err := teamStates(w, t.TeamId)
		if err != nil {
			return err
		}
		if len(existing) >= 50 {
			return types.NewQuotaExceeded("Team %s already has the maximum of 50 workflow states", t.Key)
		}
		s := &WorkflowState{
			StateId: newID("st"), TeamId: t.TeamId, Name: in.Name, Type: in.Type, Color: in.Color,
			Description: in.Description, Position: float64(len(existing)),
		}
		if in.Position != nil {
			s.Position = *in.Position
		}
		if err := putState(w, s); err != nil {
			return err
		}
		out = s
		act, _ := actorID(ctx, w, t.WorkspaceId)
		return w.emit(t.WorkspaceId, EventResourceWorkflowState, "Created", "", act, s, nil)
	})
	if err != nil {
		return nil, err
	}
	return &WorkflowStateOutput{WorkflowState: out}, nil
}

// UpdateWorkflowState renames, recolors or reorders a state.
func (e *Engine) UpdateWorkflowState(ctx context.Context, in *UpdateWorkflowStateInput) (*WorkflowStateOutput, error) {
	var out *WorkflowState
	err := e.update(func(w *txn) error {
		s, err := getState(w, in.StateId)
		if err != nil {
			return err
		}
		t, err := getTeam(w, s.TeamId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, t.WorkspaceId); err != nil {
			return err
		}
		changes := map[string]any{}
		if in.Name != nil && *in.Name != s.Name {
			if err := validateRequired("name", *in.Name, MaxNameLength); err != nil {
				return err
			}
			if err := uniqRelease(w, uniqStateName, s.TeamId, lower(s.Name)); err != nil {
				return err
			}
			if err := uniqClaim(w, uniqStateName, s.TeamId, lower(*in.Name), s.StateId, "Workflow state name"); err != nil {
				return err
			}
			changes["Name"] = s.Name
			s.Name = *in.Name
		}
		if in.Color != nil {
			if err := validateColor("Color", *in.Color); err != nil {
				return err
			}
			changed(changes, "Color", s.Color, *in.Color)
			s.Color = *in.Color
		}
		if in.Description != nil {
			changed(changes, "Description", s.Description, *in.Description)
			s.Description = *in.Description
		}
		if in.Position != nil {
			changed(changes, "Position", s.Position, *in.Position)
			s.Position = *in.Position
		}
		if err := kv.PutJSON(w, bStates, s.StateId, s); err != nil {
			return err
		}
		out = s
		act, _ := actorID(ctx, w, t.WorkspaceId)
		return w.emit(t.WorkspaceId, EventResourceWorkflowState, "Updated", "", act, s, changes)
	})
	if err != nil {
		return nil, err
	}
	return &WorkflowStateOutput{WorkflowState: out}, nil
}

// DeleteWorkflowState deletes a state that no issue uses. The team's
// default state and the last state of a type cannot be deleted.
func (e *Engine) DeleteWorkflowState(ctx context.Context, in *DeleteWorkflowStateInput) error {
	return e.update(func(w *txn) error {
		s, err := getState(w, in.StateId)
		if err != nil {
			return err
		}
		t, err := getTeam(w, s.TeamId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, t.WorkspaceId); err != nil {
			return err
		}
		if t.DefaultStateId == s.StateId {
			return types.NewConflict("Workflow state %q is the default state of team %s", s.Name, t.Key)
		}
		n, err := idxCount(w, idxStateIssues, s.StateId)
		if err != nil {
			return err
		}
		if n > 0 {
			return types.NewConflict("Workflow state %q is used by %d issues; move them first", s.Name, n)
		}
		states, err := teamStates(w, t.TeamId)
		if err != nil {
			return err
		}
		sameType := 0
		for _, o := range states {
			if o.Type == s.Type {
				sameType++
			}
		}
		if sameType <= 1 && (s.Type == StateCompleted || s.Type == StateCanceled || s.Type == StateUnstarted) {
			return types.NewConflict("Workflow state %q is the last %s state of team %s", s.Name, s.Type, t.Key)
		}
		if err := deleteStateTx(w, s); err != nil {
			return err
		}
		act, _ := actorID(ctx, w, t.WorkspaceId)
		return w.emit(t.WorkspaceId, EventResourceWorkflowState, "Deleted", "", act, s, nil)
	})
}

// ListWorkflowStates returns a team's states in board order.
func (e *Engine) ListWorkflowStates(ctx context.Context, in *ListWorkflowStatesInput) (*ListWorkflowStatesOutput, error) {
	var out []*WorkflowState
	err := e.view(func(r kv.Reader) error {
		if _, err := getTeam(r, in.TeamId); err != nil {
			return err
		}
		var err error
		out, err = teamStates(r, in.TeamId)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &ListWorkflowStatesOutput{WorkflowStates: out}, nil
}
