package tickets

import (
	"context"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// CreateCommentInput is the input of CreateComment.
type CreateCommentInput struct {
	IssueId     string `json:"IssueId"`
	Body        string `json:"Body"`
	ParentId    string `json:"ParentId,omitempty"`
	ClientToken string `json:"ClientToken,omitempty"`
}

// CommentOutput wraps a comment.
type CommentOutput struct {
	Comment *Comment `json:"Comment"`
}

// UpdateCommentInput is the input of UpdateComment.
type UpdateCommentInput struct {
	CommentId string `json:"CommentId"`
	Body      string `json:"Body"`
}

// DeleteCommentInput is the input of DeleteComment.
type DeleteCommentInput struct {
	CommentId string `json:"CommentId"`
}

// ListCommentsInput is the input of ListComments.
type ListCommentsInput struct {
	IssueId string `json:"IssueId"`
	ListInput
}

// ListCommentsOutput is the output of ListComments (oldest first).
type ListCommentsOutput struct {
	Comments  []*Comment `json:"Comments"`
	NextToken string     `json:"NextToken,omitempty"`
}

// CreateComment adds a comment to an issue. Replies (ParentId) must target a
// top-level comment of the same issue.
func (e *Engine) CreateComment(ctx context.Context, in *CreateCommentInput) (*CommentOutput, error) {
	if err := validateRequired("body", in.Body, MaxCommentLength); err != nil {
		return nil, err
	}
	var out *Comment
	err := e.update(func(w *txn) error {
		is, err := resolveIssue(w, in.IssueId)
		if err != nil {
			return err
		}
		existing, commit, err := idempotent(w, "CreateComment", in.ClientToken, in)
		if err != nil {
			return err
		}
		if existing != "" {
			out, err = getComment(w, existing)
			return err
		}
		if in.ParentId != "" {
			p, err := getComment(w, in.ParentId)
			if err != nil {
				return err
			}
			if p.IssueId != is.IssueId {
				return types.NewValidationError("Parent comment %s belongs to another issue", p.CommentId)
			}
			if p.ParentId != "" {
				in.ParentId = p.ParentId
			}
		}
		act, err := actorID(ctx, w, is.WorkspaceId)
		if err != nil {
			return err
		}
		now := types.NewTimestamp(types.Now())
		c := &Comment{
			CommentId: newID("cmt"), IssueId: is.IssueId, AuthorId: act, Body: in.Body, ParentId: in.ParentId,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := kv.PutJSON(w, bComments, c.CommentId, c); err != nil {
			return err
		}
		if err := idxPut(w, idxIssueComments, is.IssueId, c.CommentId); err != nil {
			return err
		}
		if err := w.recordEvent(is.IssueId, act, EventCommented, "", "", c.CommentId); err != nil {
			return err
		}
		if err := w.emit(is.WorkspaceId, EventResourceComment, "Created", is.Arn, act, c, nil); err != nil {
			return err
		}
		out = c
		return commit(c.CommentId)
	})
	if err != nil {
		return nil, err
	}
	return &CommentOutput{Comment: out}, nil
}

// canEditComment allows the author, workspace admins and the account itself.
func canEditComment(ctx context.Context, r kv.Reader, wsID string, c *Comment) error {
	m, err := actor(ctx, r, wsID)
	if err != nil {
		return err
	}
	if m == nil || m.Role == RoleAdmin || m.MemberId == c.AuthorId {
		return nil
	}
	return types.NewError(types.ErrAccessDenied, 403, "Only the author or an admin can change comment %s", c.CommentId)
}

// UpdateComment edits a comment's body.
func (e *Engine) UpdateComment(ctx context.Context, in *UpdateCommentInput) (*CommentOutput, error) {
	if err := validateRequired("body", in.Body, MaxCommentLength); err != nil {
		return nil, err
	}
	var out *Comment
	err := e.update(func(w *txn) error {
		c, err := getComment(w, in.CommentId)
		if err != nil {
			return err
		}
		is, err := resolveIssue(w, c.IssueId)
		if err != nil {
			return err
		}
		if err := canEditComment(ctx, w, is.WorkspaceId, c); err != nil {
			return err
		}
		old := c.Body
		now := types.NewTimestamp(types.Now())
		c.Body, c.UpdatedAt, c.EditedAt = in.Body, now, now
		if err := kv.PutJSON(w, bComments, c.CommentId, c); err != nil {
			return err
		}
		out = c
		act, _ := actorID(ctx, w, is.WorkspaceId)
		return w.emit(is.WorkspaceId, EventResourceComment, "Updated", is.Arn, act, c, map[string]any{"Body": old})
	})
	if err != nil {
		return nil, err
	}
	return &CommentOutput{Comment: out}, nil
}

// DeleteComment deletes a comment and its replies.
func (e *Engine) DeleteComment(ctx context.Context, in *DeleteCommentInput) error {
	return e.update(func(w *txn) error {
		c, err := getComment(w, in.CommentId)
		if err != nil {
			return err
		}
		is, err := resolveIssue(w, c.IssueId)
		if err != nil {
			return err
		}
		if err := canEditComment(ctx, w, is.WorkspaceId, c); err != nil {
			return err
		}
		all, err := loadAll[Comment](w, bComments, idxIssueComments, is.IssueId, "Comment")
		if err != nil {
			return err
		}
		for _, o := range all {
			if o.CommentId == c.CommentId || o.ParentId == c.CommentId {
				if err := idxDelete(w, idxIssueComments, is.IssueId, o.CommentId); err != nil {
					return err
				}
				if err := w.Delete(bComments, o.CommentId); err != nil {
					return err
				}
			}
		}
		act, _ := actorID(ctx, w, is.WorkspaceId)
		return w.emit(is.WorkspaceId, EventResourceComment, "Deleted", is.Arn, act, c, nil)
	})
}

// ListComments lists an issue's comments, oldest first.
func (e *Engine) ListComments(ctx context.Context, in *ListCommentsInput) (*ListCommentsOutput, error) {
	var all []*Comment
	err := e.view(func(r kv.Reader) error {
		is, err := resolveIssue(r, in.IssueId)
		if err != nil {
			return err
		}
		all, err = loadAll[Comment](r, bComments, idxIssueComments, is.IssueId, "Comment")
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(all, func(i, j int) bool {
		return types.TimeOf(all[i].CreatedAt).Before(types.TimeOf(all[j].CreatedAt))
	})
	page, next, err := types.Paginate(all, in.NextToken, in.MaxResults)
	if err != nil {
		return nil, err
	}
	return &ListCommentsOutput{Comments: page, NextToken: next}, nil
}
