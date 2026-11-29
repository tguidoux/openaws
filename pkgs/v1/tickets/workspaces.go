package tickets

import (
	"context"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// CreateWorkspaceInput is the input of CreateWorkspace.
type CreateWorkspaceInput struct {
	Name        string      `json:"Name"`
	UrlKey      string      `json:"UrlKey,omitempty"`
	Description string      `json:"Description,omitempty"`
	Tags        []types.Tag `json:"Tags,omitempty"`
	ClientToken string      `json:"ClientToken,omitempty"`
}

// WorkspaceOutput wraps a workspace.
type WorkspaceOutput struct {
	Workspace *Workspace `json:"Workspace"`
}

// GetWorkspaceInput is the input of GetWorkspace and DeleteWorkspace.
// GetWorkspace also accepts the workspace URL key as WorkspaceId.
type GetWorkspaceInput struct {
	WorkspaceId string `json:"WorkspaceId"`
}

// UpdateWorkspaceInput is the input of UpdateWorkspace. Nil members are unchanged.
type UpdateWorkspaceInput struct {
	WorkspaceId string  `json:"WorkspaceId"`
	Name        *string `json:"Name,omitempty"`
	UrlKey      *string `json:"UrlKey,omitempty"`
	Description *string `json:"Description,omitempty"`
}

// ListInput is the pagination input shared by List actions.
type ListInput struct {
	MaxResults int    `json:"MaxResults,omitempty"`
	NextToken  string `json:"NextToken,omitempty"`
}

// ListWorkspacesOutput is the output of ListWorkspaces.
type ListWorkspacesOutput struct {
	Workspaces []*Workspace `json:"Workspaces"`
	NextToken  string       `json:"NextToken,omitempty"`
}

// CreateWorkspace creates a workspace. When the caller's access key is not
// linked to any member yet, nothing else is created: link one with
// CreateMember (Principal).
func (e *Engine) CreateWorkspace(ctx context.Context, in *CreateWorkspaceInput) (*WorkspaceOutput, error) {
	if err := validateRequired("name", in.Name, MaxNameLength); err != nil {
		return nil, err
	}
	if err := validateLength("description", in.Description, MaxDescriptionLength); err != nil {
		return nil, err
	}
	if err := ValidateTags(in.Tags); err != nil {
		return nil, err
	}
	urlKey := in.UrlKey
	if urlKey == "" {
		urlKey = slugify(in.Name)
	}
	if err := validateURLKey(urlKey); err != nil {
		return nil, err
	}
	var out *Workspace
	err := e.update(func(w *txn) error {
		existing, commit, err := idempotent(w, "CreateWorkspace", in.ClientToken, in)
		if err != nil {
			return err
		}
		if existing != "" {
			out, err = getWorkspace(w, existing)
			return err
		}
		now := types.NewTimestamp(types.Now())
		ws := &Workspace{
			WorkspaceId: newID("ws"), Name: in.Name, UrlKey: urlKey, Description: in.Description,
			CreatedAt: now, UpdatedAt: now,
		}
		ws.Arn = e.account.ARN(types.ResourceWorkspace, ws.WorkspaceId)
		if err := uniqClaim(w, uniqUrlKey, "", urlKey, ws.WorkspaceId, "UrlKey"); err != nil {
			return err
		}
		if err := kv.PutJSON(w, bWorkspaces, ws.WorkspaceId, ws); err != nil {
			return err
		}
		if err := idxPut(w, idxWorkspaces, "all", ws.WorkspaceId); err != nil {
			return err
		}
		if err := setTagsTx(w, ws.Arn, in.Tags); err != nil {
			return err
		}
		out = ws
		return commit(ws.WorkspaceId)
	})
	if err != nil {
		return nil, err
	}
	return &WorkspaceOutput{Workspace: out}, nil
}

// GetWorkspace returns a workspace.
func (e *Engine) GetWorkspace(ctx context.Context, in *GetWorkspaceInput) (*WorkspaceOutput, error) {
	var out *Workspace
	err := e.view(func(r kv.Reader) error {
		var err error
		out, err = getWorkspace(r, in.WorkspaceId)
		if types.IsCode(err, types.ErrResourceNotFound) {
			if id, uerr := uniqGet(r, uniqUrlKey, "", in.WorkspaceId); uerr == nil {
				out, err = getWorkspace(r, id)
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return &WorkspaceOutput{Workspace: out}, nil
}

// UpdateWorkspace changes a workspace's name, URL key or description.
func (e *Engine) UpdateWorkspace(ctx context.Context, in *UpdateWorkspaceInput) (*WorkspaceOutput, error) {
	var out *Workspace
	err := e.update(func(w *txn) error {
		ws, err := getWorkspace(w, in.WorkspaceId)
		if err != nil {
			return err
		}
		if err := requireAdmin(ctx, w, ws.WorkspaceId); err != nil {
			return err
		}
		changes := map[string]any{}
		if in.Name != nil {
			if err := validateRequired("name", *in.Name, MaxNameLength); err != nil {
				return err
			}
			changed(changes, "Name", ws.Name, *in.Name)
			ws.Name = *in.Name
		}
		if in.Description != nil {
			if err := validateLength("description", *in.Description, MaxDescriptionLength); err != nil {
				return err
			}
			changed(changes, "Description", ws.Description, *in.Description)
			ws.Description = *in.Description
		}
		if in.UrlKey != nil && *in.UrlKey != ws.UrlKey {
			if err := validateURLKey(*in.UrlKey); err != nil {
				return err
			}
			if err := uniqClaim(w, uniqUrlKey, "", *in.UrlKey, ws.WorkspaceId, "UrlKey"); err != nil {
				return err
			}
			if err := uniqRelease(w, uniqUrlKey, "", ws.UrlKey); err != nil {
				return err
			}
			changes["UrlKey"] = ws.UrlKey
			ws.UrlKey = *in.UrlKey
		}
		ws.UpdatedAt = types.NewTimestamp(types.Now())
		if err := kv.PutJSON(w, bWorkspaces, ws.WorkspaceId, ws); err != nil {
			return err
		}
		out = ws
		act, _ := actorID(ctx, w, ws.WorkspaceId)
		return w.emit(ws.WorkspaceId, EventResourceWorkspace, "Updated", ws.Arn, act, ws, changes)
	})
	if err != nil {
		return nil, err
	}
	return &WorkspaceOutput{Workspace: out}, nil
}

// DeleteWorkspace deletes an empty workspace. Teams, projects, labels,
// webhooks and members must be deleted first (ConflictException otherwise).
func (e *Engine) DeleteWorkspace(ctx context.Context, in *GetWorkspaceInput) error {
	return e.update(func(w *txn) error {
		ws, err := getWorkspace(w, in.WorkspaceId)
		if err != nil {
			return err
		}
		if err := requireAdmin(ctx, w, ws.WorkspaceId); err != nil {
			return err
		}
		for _, c := range []struct{ idx, what string }{
			{idxWsTeams, "teams"}, {idxWsProjects, "projects"}, {idxWsLabels, "labels"}, {idxWsWebhooks, "webhooks"},
		} {
			n, err := idxCount(w, c.idx, ws.WorkspaceId)
			if err != nil {
				return err
			}
			if n > 0 {
				return types.NewConflict("Workspace %s still has %d %s; delete them first", ws.WorkspaceId, n, c.what)
			}
		}
		members, err := idxList(w, idxWsMembers, ws.WorkspaceId)
		if err != nil {
			return err
		}
		for _, id := range members {
			if err := deleteMemberTx(w, id); err != nil {
				return err
			}
		}
		if err := uniqRelease(w, uniqUrlKey, "", ws.UrlKey); err != nil {
			return err
		}
		if err := idxDelete(w, idxWorkspaces, "all", ws.WorkspaceId); err != nil {
			return err
		}
		if err := deleteTagsTx(w, ws.Arn); err != nil {
			return err
		}
		return w.Delete(bWorkspaces, ws.WorkspaceId)
	})
}

// ListWorkspaces lists workspaces sorted by name.
func (e *Engine) ListWorkspaces(ctx context.Context, in *ListInput) (*ListWorkspacesOutput, error) {
	var all []*Workspace
	err := e.view(func(r kv.Reader) error {
		var err error
		all, err = loadAll[Workspace](r, bWorkspaces, idxWorkspaces, "all", "Workspace")
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(all, func(i, j int) bool { return lower(all[i].Name) < lower(all[j].Name) })
	page, next, err := types.Paginate(all, in.NextToken, in.MaxResults)
	if err != nil {
		return nil, err
	}
	return &ListWorkspacesOutput{Workspaces: page, NextToken: next}, nil
}
