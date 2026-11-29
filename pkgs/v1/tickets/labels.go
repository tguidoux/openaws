package tickets

import (
	"context"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// CreateLabelInput is the input of CreateLabel. Labels without TeamId are
// available to every team of the workspace.
type CreateLabelInput struct {
	WorkspaceId string `json:"WorkspaceId"`
	TeamId      string `json:"TeamId,omitempty"`
	Name        string `json:"Name"`
	Color       string `json:"Color,omitempty"`
	Description string `json:"Description,omitempty"`
}

// LabelOutput wraps a label.
type LabelOutput struct {
	Label *Label `json:"Label"`
}

// UpdateLabelInput is the input of UpdateLabel.
type UpdateLabelInput struct {
	LabelId     string  `json:"LabelId"`
	Name        *string `json:"Name,omitempty"`
	Color       *string `json:"Color,omitempty"`
	Description *string `json:"Description,omitempty"`
}

// DeleteLabelInput is the input of DeleteLabel.
type DeleteLabelInput struct {
	LabelId string `json:"LabelId"`
}

// ListLabelsInput is the input of ListLabels. With TeamId, workspace labels
// and that team's labels are returned.
type ListLabelsInput struct {
	WorkspaceId string `json:"WorkspaceId"`
	TeamId      string `json:"TeamId,omitempty"`
	ListInput
}

// ListLabelsOutput is the output of ListLabels.
type ListLabelsOutput struct {
	Labels    []*Label `json:"Labels"`
	NextToken string   `json:"NextToken,omitempty"`
}

func labelScope(l *Label) string {
	if l.TeamId != "" {
		return l.TeamId
	}
	return l.WorkspaceId
}

// CreateLabel creates a label.
func (e *Engine) CreateLabel(ctx context.Context, in *CreateLabelInput) (*LabelOutput, error) {
	if err := validateRequired("name", in.Name, 80); err != nil {
		return nil, err
	}
	if in.Color == "" {
		in.Color = "#5e6ad2"
	}
	if err := validateColor("Color", in.Color); err != nil {
		return nil, err
	}
	var out *Label
	err := e.update(func(w *txn) error {
		ws, err := getWorkspace(w, in.WorkspaceId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, ws.WorkspaceId); err != nil {
			return err
		}
		if in.TeamId != "" {
			t, err := getTeam(w, in.TeamId)
			if err != nil {
				return err
			}
			if t.WorkspaceId != ws.WorkspaceId {
				return types.NewValidationError("Team %s does not belong to workspace %s", t.TeamId, ws.WorkspaceId)
			}
		}
		l := &Label{
			LabelId: newID("lbl"), WorkspaceId: ws.WorkspaceId, TeamId: in.TeamId, Name: in.Name,
			Color: in.Color, Description: in.Description, CreatedAt: types.NewTimestamp(types.Now()),
		}
		l.Arn = e.account.ARN(types.ResourceLabel, l.LabelId)
		if err := uniqClaim(w, uniqLabelName, labelScope(l), lower(l.Name), l.LabelId, "Label name"); err != nil {
			return err
		}
		if err := kv.PutJSON(w, bLabels, l.LabelId, l); err != nil {
			return err
		}
		if err := idxPut(w, idxWsLabels, ws.WorkspaceId, l.LabelId); err != nil {
			return err
		}
		out = l
		act, _ := actorID(ctx, w, ws.WorkspaceId)
		return w.emit(ws.WorkspaceId, EventResourceLabel, "Created", l.Arn, act, l, nil)
	})
	if err != nil {
		return nil, err
	}
	return &LabelOutput{Label: out}, nil
}

// UpdateLabel renames or recolors a label.
func (e *Engine) UpdateLabel(ctx context.Context, in *UpdateLabelInput) (*LabelOutput, error) {
	var out *Label
	err := e.update(func(w *txn) error {
		l, err := getLabel(w, in.LabelId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, l.WorkspaceId); err != nil {
			return err
		}
		changes := map[string]any{}
		if in.Name != nil && *in.Name != l.Name {
			if err := validateRequired("name", *in.Name, 80); err != nil {
				return err
			}
			if err := uniqRelease(w, uniqLabelName, labelScope(l), lower(l.Name)); err != nil {
				return err
			}
			if err := uniqClaim(w, uniqLabelName, labelScope(l), lower(*in.Name), l.LabelId, "Label name"); err != nil {
				return err
			}
			changes["Name"] = l.Name
			l.Name = *in.Name
		}
		if in.Color != nil {
			if err := validateColor("Color", *in.Color); err != nil {
				return err
			}
			changed(changes, "Color", l.Color, *in.Color)
			l.Color = *in.Color
		}
		if in.Description != nil {
			changed(changes, "Description", l.Description, *in.Description)
			l.Description = *in.Description
		}
		if err := kv.PutJSON(w, bLabels, l.LabelId, l); err != nil {
			return err
		}
		out = l
		act, _ := actorID(ctx, w, l.WorkspaceId)
		return w.emit(l.WorkspaceId, EventResourceLabel, "Updated", l.Arn, act, l, changes)
	})
	if err != nil {
		return nil, err
	}
	return &LabelOutput{Label: out}, nil
}

// DeleteLabel deletes a label and removes it from every issue.
func (e *Engine) DeleteLabel(ctx context.Context, in *DeleteLabelInput) error {
	return e.update(func(w *txn) error {
		l, err := getLabel(w, in.LabelId)
		if err != nil {
			return err
		}
		if err := requireWriter(ctx, w, l.WorkspaceId); err != nil {
			return err
		}
		act, _ := actorID(ctx, w, l.WorkspaceId)
		issues, err := idxList(w, idxLabelIssues, l.LabelId)
		if err != nil {
			return err
		}
		for _, id := range issues {
			is, err := getIssueByID(w, id)
			if err != nil {
				continue
			}
			labels := append([]string{}, is.LabelIds...)
			if i := indexOf(labels, l.LabelId); i >= 0 {
				labels = append(labels[:i], labels[i+1:]...)
			}
			if _, err := w.applyIssueUpdate(ctx, is, &UpdateIssueInput{LabelIds: &labels}, act); err != nil {
				return err
			}
		}
		if err := w.emit(l.WorkspaceId, EventResourceLabel, "Deleted", l.Arn, act, l, nil); err != nil {
			return err
		}
		return deleteLabelTx(w, l)
	})
}

func deleteLabelTx(w *txn, l *Label) error {
	if err := uniqRelease(w, uniqLabelName, labelScope(l), lower(l.Name)); err != nil {
		return err
	}
	if err := idxDelete(w, idxWsLabels, l.WorkspaceId, l.LabelId); err != nil {
		return err
	}
	return w.Delete(bLabels, l.LabelId)
}

// ListLabels lists labels sorted by name.
func (e *Engine) ListLabels(ctx context.Context, in *ListLabelsInput) (*ListLabelsOutput, error) {
	var all []*Label
	err := e.view(func(r kv.Reader) error {
		if _, err := getWorkspace(r, in.WorkspaceId); err != nil {
			return err
		}
		var err error
		all, err = loadAll[Label](r, bLabels, idxWsLabels, in.WorkspaceId, "Label")
		return err
	})
	if err != nil {
		return nil, err
	}
	if in.TeamId != "" {
		filtered := all[:0]
		for _, l := range all {
			if l.TeamId == "" || l.TeamId == in.TeamId {
				filtered = append(filtered, l)
			}
		}
		all = filtered
	}
	sort.Slice(all, func(i, j int) bool { return lower(all[i].Name) < lower(all[j].Name) })
	page, next, err := types.Paginate(all, in.NextToken, in.MaxResults)
	if err != nil {
		return nil, err
	}
	return &ListLabelsOutput{Labels: page, NextToken: next}, nil
}
