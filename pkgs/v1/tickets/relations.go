package tickets

import (
	"context"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// CreateIssueRelationInput is the input of CreateIssueRelation. Type is
// BLOCKS, BLOCKED_BY, DUPLICATE, DUPLICATED_BY or RELATED (inverse types are
// stored from the other issue's side).
type CreateIssueRelationInput struct {
	IssueId        string `json:"IssueId"`
	RelatedIssueId string `json:"RelatedIssueId"`
	Type           string `json:"Type"`
}

// IssueRelationOutput wraps a relation.
type IssueRelationOutput struct {
	IssueRelation *IssueRelation `json:"IssueRelation"`
}

// DeleteIssueRelationInput is the input of DeleteIssueRelation.
type DeleteIssueRelationInput struct {
	RelationId string `json:"RelationId"`
}

// ListIssueRelationsInput is the input of ListIssueRelations.
type ListIssueRelationsInput struct {
	IssueId string `json:"IssueId"`
}

// ListIssueRelationsOutput is the output of ListIssueRelations. Relations
// are returned from IssueId's point of view (BLOCKED_BY for an issue that
// another one blocks).
type ListIssueRelationsOutput struct {
	Relations []*IssueRelation `json:"Relations"`
}

var relationTypes = []string{RelationBlocks, RelationBlockedBy, RelationDuplicate, RelationDuplicatedBy, RelationRelated}

var inverseRelation = map[string]string{
	RelationBlocks: RelationBlockedBy, RelationBlockedBy: RelationBlocks,
	RelationDuplicate: RelationDuplicatedBy, RelationDuplicatedBy: RelationDuplicate,
	RelationRelated: RelationRelated,
}

// CreateIssueRelation links two issues of the same workspace.
func (e *Engine) CreateIssueRelation(ctx context.Context, in *CreateIssueRelationInput) (*IssueRelationOutput, error) {
	if err := validateEnum("type", in.Type, relationTypes); err != nil {
		return nil, err
	}
	var out *IssueRelation
	err := e.update(func(w *txn) error {
		a, err := resolveIssue(w, in.IssueId)
		if err != nil {
			return err
		}
		b, err := resolveIssueIn(w, a.WorkspaceId, in.RelatedIssueId)
		if err != nil {
			return err
		}
		if a.IssueId == b.IssueId {
			return types.NewValidationError("An issue cannot be related to itself")
		}
		if a.WorkspaceId != b.WorkspaceId {
			return types.NewValidationError("Related issues must belong to the same workspace")
		}
		typ := in.Type
		// Store inverse types from the other side so each pair has one form.
		if typ == RelationBlockedBy || typ == RelationDuplicatedBy {
			a, b, typ = b, a, inverseRelation[typ]
		}
		existing, err := loadAll[IssueRelation](w, bRelations, idxIssueRelations, a.IssueId, "IssueRelation")
		if err != nil {
			return err
		}
		for _, r := range existing {
			if (r.IssueId == a.IssueId && r.RelatedIssueId == b.IssueId) || (r.IssueId == b.IssueId && r.RelatedIssueId == a.IssueId) {
				return types.NewConflict("Issues %s and %s are already related (%s)", a.Identifier, b.Identifier, r.Type)
			}
		}
		act, err := actorID(ctx, w, a.WorkspaceId)
		if err != nil {
			return err
		}
		rel := &IssueRelation{
			RelationId: newID("rel"), IssueId: a.IssueId, RelatedIssueId: b.IssueId, Type: typ,
			CreatorId: act, CreatedAt: types.NewTimestamp(types.Now()),
		}
		if err := kv.PutJSON(w, bRelations, rel.RelationId, rel); err != nil {
			return err
		}
		for _, id := range []string{a.IssueId, b.IssueId} {
			if err := idxPut(w, idxIssueRelations, id, rel.RelationId); err != nil {
				return err
			}
		}
		if err := w.recordEvent(a.IssueId, act, EventRelationAdded, typ, "", b.Identifier); err != nil {
			return err
		}
		if err := w.recordEvent(b.IssueId, act, EventRelationAdded, inverseRelation[typ], "", a.Identifier); err != nil {
			return err
		}
		out = rel
		return w.emit(a.WorkspaceId, EventResourceIssueRelation, "Created", a.Arn, act, rel, nil)
	})
	if err != nil {
		return nil, err
	}
	return &IssueRelationOutput{IssueRelation: out}, nil
}

// DeleteIssueRelation removes a relation.
func (e *Engine) DeleteIssueRelation(ctx context.Context, in *DeleteIssueRelationInput) error {
	return e.update(func(w *txn) error {
		rel, err := getRelation(w, in.RelationId)
		if err != nil {
			return err
		}
		a, err := resolveIssue(w, rel.IssueId)
		if err != nil {
			return err
		}
		act, err := actorID(ctx, w, a.WorkspaceId)
		if err != nil {
			return err
		}
		if b, err := resolveIssue(w, rel.RelatedIssueId); err == nil {
			if err := w.recordEvent(a.IssueId, act, EventRelationRemoved, rel.Type, b.Identifier, ""); err != nil {
				return err
			}
			if err := w.recordEvent(b.IssueId, act, EventRelationRemoved, inverseRelation[rel.Type], a.Identifier, ""); err != nil {
				return err
			}
		}
		if err := w.emit(a.WorkspaceId, EventResourceIssueRelation, "Deleted", a.Arn, act, rel, nil); err != nil {
			return err
		}
		return deleteRelationTx(w, rel)
	})
}

func deleteRelationTx(w *txn, rel *IssueRelation) error {
	for _, id := range []string{rel.IssueId, rel.RelatedIssueId} {
		if err := idxDelete(w, idxIssueRelations, id, rel.RelationId); err != nil {
			return err
		}
	}
	return w.Delete(bRelations, rel.RelationId)
}

// ListIssueRelations lists an issue's relations from its point of view.
func (e *Engine) ListIssueRelations(ctx context.Context, in *ListIssueRelationsInput) (*ListIssueRelationsOutput, error) {
	out := []*IssueRelation{}
	err := e.view(func(r kv.Reader) error {
		is, err := resolveIssue(r, in.IssueId)
		if err != nil {
			return err
		}
		rels, err := loadAll[IssueRelation](r, bRelations, idxIssueRelations, is.IssueId, "IssueRelation")
		if err != nil {
			return err
		}
		for _, rel := range rels {
			if rel.RelatedIssueId == is.IssueId {
				rel = &IssueRelation{
					RelationId: rel.RelationId, IssueId: is.IssueId, RelatedIssueId: rel.IssueId,
					Type: inverseRelation[rel.Type], CreatorId: rel.CreatorId, CreatedAt: rel.CreatedAt,
				}
			}
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		return types.TimeOf(out[i].CreatedAt).Before(types.TimeOf(out[j].CreatedAt))
	})
	return &ListIssueRelationsOutput{Relations: out}, nil
}
