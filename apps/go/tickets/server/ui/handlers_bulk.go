package ui

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// bulkIssues applies one action to the issues selected on a list. Every
// selected issue is attempted; the ones the engine refuses are reported and
// the others are handled.
//
//	archive / unarchive / delete   need no value
//	state                          sets the status: the "bulk_state" field is
//	                               a state type (started, completed, ...),
//	                               resolved to the state of that type of
//	                               each issue's team
//	assign                         sets the assignee: the "bulk_assignee"
//	                               field is a member ID, empty to unassign
func (h *handler) bulkIssues(w http.ResponseWriter, r *http.Request) {
	app := h.loadApp(w, r, "issues")
	if app == nil {
		return
	}
	backPath := back(r, app.Base+"/issues")
	sel, err := sharedui.ParseBulk(r)
	if err != nil {
		redirect(w, r, backPath, "error", err.Error())
		return
	}
	// Each action that needs one reads its own field, so the other field
	// (submitted too, as both selects are in the form) is ignored. The
	// fields are named bulk_* so they never collide with the filter form's
	// "state" and "assignee" fields of the same page.
	value := ""
	switch sel.Action {
	case "state":
		value = r.FormValue("bulk_state")
		if value == "" {
			redirect(w, r, backPath, "error", "choose a status to apply")
			return
		}
	case "assign":
		value = r.FormValue("bulk_assignee")
	}
	ctx := h.ctx(r)
	done, failed := 0, []string{}
	for _, ref := range sel.IDs {
		if err := h.applyBulkIssue(ctx, app, sel.Action, value, ref); err != nil {
			failed = append(failed, ref+": "+types.AsError(err).Message())
			continue
		}
		done++
	}
	msg := fmt.Sprintf("%d %s %s", done, plural(done, "issue"), bulkIssueVerb(sel.Action))
	if len(failed) > 0 {
		redirect(w, r, backPath, "error", fmt.Sprintf("%s. %d not handled: %s", msg, len(failed), strings.Join(failed, "; ")))
		return
	}
	redirect(w, r, backPath, "success", msg)
}

func (h *handler) applyBulkIssue(ctx context.Context, app *appContext, action, value, ref string) error {
	cur, err := h.engine.GetIssue(ctx, &tickets.GetIssueInput{IssueId: ref, WorkspaceId: app.Workspace.WorkspaceId})
	if err != nil {
		return err
	}
	id := cur.Issue.IssueId
	switch action {
	case "archive":
		_, err = h.engine.ArchiveIssue(ctx, &tickets.GetIssueInput{IssueId: id})
	case "unarchive":
		_, err = h.engine.UnarchiveIssue(ctx, &tickets.GetIssueInput{IssueId: id})
	case "delete":
		err = h.engine.DeleteIssue(ctx, &tickets.GetIssueInput{IssueId: id})
	case "state":
		s := app.statesOfType(cur.Issue.TeamId, value)
		if s == nil {
			return types.NewValidationError("Team has no %s state", value)
		}
		_, err = h.engine.UpdateIssue(ctx, &tickets.UpdateIssueInput{IssueId: id, StateId: &s.StateId})
	case "assign":
		_, err = h.engine.UpdateIssue(ctx, &tickets.UpdateIssueInput{IssueId: id, AssigneeId: &value})
	default:
		return types.NewValidationError("Unsupported action %q", action)
	}
	return err
}

func bulkIssueVerb(action string) string {
	switch action {
	case "archive":
		return "archived"
	case "unarchive":
		return "restored"
	case "state":
		return "updated"
	case "assign":
		return "assigned"
	}
	return "deleted"
}

func plural(n int, noun string) string {
	if n == 1 {
		return noun
	}
	return noun + "s"
}
