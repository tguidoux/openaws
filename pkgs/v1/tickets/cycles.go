package tickets

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// CreateCycleInput is the input of CreateCycle.
type CreateCycleInput struct {
	TeamId      string           `json:"TeamId"`
	Name        string           `json:"Name,omitempty"`
	Description string           `json:"Description,omitempty"`
	StartsAt    *types.Timestamp `json:"StartsAt"`
	EndsAt      *types.Timestamp `json:"EndsAt"`
	Tags        []types.Tag      `json:"Tags,omitempty"`
	ClientToken string           `json:"ClientToken,omitempty"`
}

// CycleOutput wraps a cycle.
type CycleOutput struct {
	Cycle *Cycle `json:"Cycle"`
}

// GetCycleInput is the input of GetCycle and DeleteCycle.
type GetCycleInput struct {
	CycleId string `json:"CycleId"`
}

// UpdateCycleInput is the input of UpdateCycle.
type UpdateCycleInput struct {
	CycleId     string           `json:"CycleId"`
	Name        *string          `json:"Name,omitempty"`
	Description *string          `json:"Description,omitempty"`
	StartsAt    *types.Timestamp `json:"StartsAt,omitempty"`
	EndsAt      *types.Timestamp `json:"EndsAt,omitempty"`
}

// CompleteCycleInput is the input of CompleteCycle. Unfinished issues move
// to RolloverCycleId when set (it must be an uncompleted cycle of the same
// team); otherwise they are removed from the cycle.
type CompleteCycleInput struct {
	CycleId         string `json:"CycleId"`
	RolloverCycleId string `json:"RolloverCycleId,omitempty"`
}

// CompleteCycleOutput is the output of CompleteCycle.
type CompleteCycleOutput struct {
	Cycle *Cycle `json:"Cycle"`
	// RolledOverIssueIds lists the unfinished issues moved out of the cycle.
	RolledOverIssueIds []string `json:"RolledOverIssueIds"`
}

// ListCyclesInput is the input of ListCycles.
type ListCyclesInput struct {
	TeamId string `json:"TeamId"`
	// Status filters by UPCOMING, ACTIVE or COMPLETED.
	Status string `json:"Status,omitempty"`
	ListInput
}

// ListCyclesOutput is the output of ListCycles (by number, newest first).
type ListCyclesOutput struct {
	Cycles    []*Cycle `json:"Cycles"`
	NextToken string   `json:"NextToken,omitempty"`
}

func cycleStatus(c *Cycle, now time.Time) string {
	switch {
	case c.CompletedAt != nil:
		return CycleCompleted
	case now.Before(types.TimeOf(c.StartsAt)):
		return CycleUpcoming
	}
	return CycleActive
}

func withCycleStats(r kv.Reader, c *Cycle) error {
	c.Status = cycleStatus(c, types.Now())
	var err error
	c.Progress, err = progressOf(r, idxCycleIssues, c.CycleId)
	return err
}

func validateCycleWindow(starts, ends *types.Timestamp) error {
	if starts == nil || ends == nil {
		return types.NewValidationError("StartsAt and EndsAt are required")
	}
	if !ends.After(starts.Time) {
		return types.NewValidationError("EndsAt must be after StartsAt")
	}
	if ends.Sub(starts.Time) > 365*24*time.Hour {
		return types.NewValidationError("A cycle can last at most 365 days")
	}
	return nil
}

// checkCycleOverlap rejects cycles overlapping another uncompleted cycle of
// the team, which is how Linear keeps one active cycle at a time.
func checkCycleOverlap(r kv.Reader, c *Cycle) error {
	cycles, err := loadAll[Cycle](r, bCycles, idxTeamCycles, c.TeamId, "Cycle")
	if err != nil {
		return err
	}
	for _, o := range cycles {
		if o.CycleId == c.CycleId || o.CompletedAt != nil {
			continue
		}
		if c.StartsAt.Before(o.EndsAt.Time) && o.StartsAt.Before(c.EndsAt.Time) {
			return types.NewConflict("Cycle overlaps cycle %d of the same team", o.Number)
		}
	}
	return nil
}

// CreateCycle creates the team's next cycle.
func (e *Engine) CreateCycle(ctx context.Context, in *CreateCycleInput) (*CycleOutput, error) {
	if err := validateCycleWindow(in.StartsAt, in.EndsAt); err != nil {
		return nil, err
	}
	if err := validateLength("name", in.Name, MaxNameLength); err != nil {
		return nil, err
	}
	if err := ValidateTags(in.Tags); err != nil {
		return nil, err
	}
	var out *Cycle
	err := e.update(func(w *txn) error {
		t, err := getTeam(w, in.TeamId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, t.WorkspaceId); err != nil {
			return err
		}
		existing, commit, err := idempotent(w, "CreateCycle", in.ClientToken, in)
		if err != nil {
			return err
		}
		if existing != "" {
			c, err := getCycle(w, existing)
			if err == nil {
				err = withCycleStats(w, c)
			}
			out = c
			return err
		}
		cycles, err := loadAll[Cycle](w, bCycles, idxTeamCycles, t.TeamId, "Cycle")
		if err != nil {
			return err
		}
		number := 1
		for _, o := range cycles {
			number = max(number, o.Number+1)
		}
		c := &Cycle{
			CycleId: newID("cyc"), WorkspaceId: t.WorkspaceId, TeamId: t.TeamId, Number: number, Name: in.Name,
			Description: in.Description, StartsAt: in.StartsAt, EndsAt: in.EndsAt,
			CreatedAt: types.NewTimestamp(types.Now()),
		}
		c.Arn = e.account.ARN(types.ResourceCycle, c.CycleId)
		if err := checkCycleOverlap(w, c); err != nil {
			return err
		}
		if err := uniqClaim(w, uniqCycleNum, t.TeamId, fmt.Sprint(number), c.CycleId, "Cycle number"); err != nil {
			return err
		}
		if err := kv.PutJSON(w, bCycles, c.CycleId, c); err != nil {
			return err
		}
		if err := idxPut(w, idxTeamCycles, t.TeamId, c.CycleId); err != nil {
			return err
		}
		if err := setTagsTx(w, c.Arn, in.Tags); err != nil {
			return err
		}
		if err := withCycleStats(w, c); err != nil {
			return err
		}
		out = c
		act, _ := actorID(ctx, w, t.WorkspaceId)
		if err := w.emit(t.WorkspaceId, EventResourceCycle, "Created", c.Arn, act, c, nil); err != nil {
			return err
		}
		return commit(c.CycleId)
	})
	if err != nil {
		return nil, err
	}
	return &CycleOutput{Cycle: out}, nil
}

// GetCycle returns a cycle with its status and progress.
func (e *Engine) GetCycle(ctx context.Context, in *GetCycleInput) (*CycleOutput, error) {
	var out *Cycle
	err := e.view(func(r kv.Reader) error {
		c, err := getCycle(r, in.CycleId)
		if err != nil {
			return err
		}
		out = c
		return withCycleStats(r, c)
	})
	if err != nil {
		return nil, err
	}
	return &CycleOutput{Cycle: out}, nil
}

// UpdateCycle changes a cycle that is not completed.
func (e *Engine) UpdateCycle(ctx context.Context, in *UpdateCycleInput) (*CycleOutput, error) {
	var out *Cycle
	err := e.update(func(w *txn) error {
		c, err := getCycle(w, in.CycleId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, c.WorkspaceId); err != nil {
			return err
		}
		if c.CompletedAt != nil {
			return types.NewConflict("Cycle %d is completed", c.Number)
		}
		old := *c
		if in.Name != nil {
			if err := validateLength("name", *in.Name, MaxNameLength); err != nil {
				return err
			}
			c.Name = *in.Name
		}
		if in.Description != nil {
			c.Description = *in.Description
		}
		if in.StartsAt != nil {
			c.StartsAt = in.StartsAt
		}
		if in.EndsAt != nil {
			c.EndsAt = in.EndsAt
		}
		if err := validateCycleWindow(c.StartsAt, c.EndsAt); err != nil {
			return err
		}
		if err := checkCycleOverlap(w, c); err != nil {
			return err
		}
		if err := kv.PutJSON(w, bCycles, c.CycleId, c); err != nil {
			return err
		}
		if err := withCycleStats(w, c); err != nil {
			return err
		}
		changes := map[string]any{}
		changed(changes, "Name", old.Name, c.Name)
		changed(changes, "Description", old.Description, c.Description)
		if !old.StartsAt.Equal(c.StartsAt.Time) {
			changes["StartsAt"] = old.StartsAt
		}
		if !old.EndsAt.Equal(c.EndsAt.Time) {
			changes["EndsAt"] = old.EndsAt
		}
		out = c
		act, _ := actorID(ctx, w, c.WorkspaceId)
		return w.emit(c.WorkspaceId, EventResourceCycle, "Updated", c.Arn, act, c, changes)
	})
	if err != nil {
		return nil, err
	}
	return &CycleOutput{Cycle: out}, nil
}

// CompleteCycle closes a cycle and rolls its unfinished issues over.
func (e *Engine) CompleteCycle(ctx context.Context, in *CompleteCycleInput) (*CompleteCycleOutput, error) {
	out := &CompleteCycleOutput{RolledOverIssueIds: []string{}}
	err := e.update(func(w *txn) error {
		c, err := getCycle(w, in.CycleId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, c.WorkspaceId); err != nil {
			return err
		}
		if c.CompletedAt != nil {
			return types.NewConflict("Cycle %d is already completed", c.Number)
		}
		if in.RolloverCycleId != "" {
			next, err := getCycle(w, in.RolloverCycleId)
			if err != nil {
				return err
			}
			if next.TeamId != c.TeamId || next.CycleId == c.CycleId || next.CompletedAt != nil {
				return types.NewValidationError("RolloverCycleId must be another uncompleted cycle of the same team")
			}
		}
		act, _ := actorID(ctx, w, c.WorkspaceId)
		ids, err := idxList(w, idxCycleIssues, c.CycleId)
		if err != nil {
			return err
		}
		for _, id := range ids {
			is, err := getIssueByID(w, id)
			if err != nil || is.StateType == StateCompleted || is.StateType == StateCanceled {
				continue
			}
			target := in.RolloverCycleId
			if _, err := w.applyIssueUpdate(ctx, is, &UpdateIssueInput{CycleId: &target}, act); err != nil {
				return err
			}
			out.RolledOverIssueIds = append(out.RolledOverIssueIds, is.IssueId)
		}
		c.CompletedAt = types.NewTimestamp(types.Now())
		if err := kv.PutJSON(w, bCycles, c.CycleId, c); err != nil {
			return err
		}
		if err := withCycleStats(w, c); err != nil {
			return err
		}
		out.Cycle = c
		return w.emit(c.WorkspaceId, EventResourceCycle, "Completed", c.Arn, act, c, nil)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DeleteCycle deletes a cycle; its issues are removed from it.
func (e *Engine) DeleteCycle(ctx context.Context, in *GetCycleInput) error {
	return e.update(func(w *txn) error {
		c, err := getCycle(w, in.CycleId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, c.WorkspaceId); err != nil {
			return err
		}
		act, _ := actorID(ctx, w, c.WorkspaceId)
		ids, err := idxList(w, idxCycleIssues, c.CycleId)
		if err != nil {
			return err
		}
		empty := ""
		for _, id := range ids {
			is, err := getIssueByID(w, id)
			if err != nil {
				continue
			}
			if _, err := w.applyIssueUpdate(ctx, is, &UpdateIssueInput{CycleId: &empty}, act); err != nil {
				return err
			}
		}
		if err := w.emit(c.WorkspaceId, EventResourceCycle, "Deleted", c.Arn, act, c, nil); err != nil {
			return err
		}
		return deleteCycleTx(w, c)
	})
}

func deleteCycleTx(w *txn, c *Cycle) error {
	if err := uniqRelease(w, uniqCycleNum, c.TeamId, fmt.Sprint(c.Number)); err != nil {
		return err
	}
	if err := idxDelete(w, idxTeamCycles, c.TeamId, c.CycleId); err != nil {
		return err
	}
	if err := deleteTagsTx(w, c.Arn); err != nil {
		return err
	}
	return w.Delete(bCycles, c.CycleId)
}

// ListCycles lists a team's cycles, newest first.
func (e *Engine) ListCycles(ctx context.Context, in *ListCyclesInput) (*ListCyclesOutput, error) {
	if in.Status != "" {
		if err := validateEnum("status", in.Status, []string{CycleUpcoming, CycleActive, CycleCompleted}); err != nil {
			return nil, err
		}
	}
	var all []*Cycle
	err := e.view(func(r kv.Reader) error {
		if _, err := getTeam(r, in.TeamId); err != nil {
			return err
		}
		cycles, err := loadAll[Cycle](r, bCycles, idxTeamCycles, in.TeamId, "Cycle")
		if err != nil {
			return err
		}
		for _, c := range cycles {
			if err := withCycleStats(r, c); err != nil {
				return err
			}
			if in.Status == "" || c.Status == in.Status {
				all = append(all, c)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Number > all[j].Number })
	page, next, err := types.Paginate(all, in.NextToken, in.MaxResults)
	if err != nil {
		return nil, err
	}
	return &ListCyclesOutput{Cycles: page, NextToken: next}, nil
}
