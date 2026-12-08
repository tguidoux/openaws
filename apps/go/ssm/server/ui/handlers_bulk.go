package ui

import (
	"fmt"
	"net/http"
	"strings"

	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/commands"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/documents"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/instances"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/parameters"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/sessions"
)

// Bulk actions on the list pages: the rows selected on a page are posted to
// one endpoint that applies the action to each of them. Every selected row
// is attempted; the rows the engine refuses (a document still in use, a
// command that already finished, ...) are reported and the others are
// handled.

// bulkList names what the rows of one list are, for the result message.
type bulkList struct {
	singular string
	plural   string
}

// bulkApply applies one bulk action to the selected ids and returns how many
// were handled and why the others were not.
type bulkApply func(h *handler, r *http.Request, action string, ids []string) (done int, failed []string)

var bulkLists = map[string]struct {
	list  bulkList
	back  string
	apply bulkApply
}{
	"parameters":  {bulkList{"parameter", "parameters"}, "/parameters", bulkParameters},
	"documents":   {bulkList{"document", "documents"}, "/documents", bulkDocuments},
	"instances":   {bulkList{"instance", "instances"}, "/instances", bulkInstances},
	"activations": {bulkList{"activation", "activations"}, "/instances", bulkActivations},
	"commands":    {bulkList{"command", "commands"}, "/commands", bulkCommands},
	"sessions":    {bulkList{"session", "sessions"}, "/sessions", bulkSessions},
}

// handleBulk applies the action chosen on a list page to its selected rows.
// The list is the first path segment of "/<list>/bulk".
func (h *handler) handleBulk(w http.ResponseWriter, r *http.Request) {
	name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	bl, ok := bulkLists[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	sel, err := sharedui.ParseBulk(r)
	if err != nil {
		redirect(w, r, bl.back, "error", err.Error())
		return
	}
	done, failed := bl.apply(h, r, sel.Action, sel.IDs)
	noun := bl.list.plural
	if done == 1 {
		noun = bl.list.singular
	}
	msg := fmt.Sprintf("%d %s %s", done, noun, bulkVerb(sel.Action))
	if len(failed) > 0 {
		redirect(w, r, bl.back, "error", fmt.Sprintf("%s. %d not %s: %s", msg, len(failed), bulkPast(sel.Action), strings.Join(failed, "; ")))
		return
	}
	redirect(w, r, bl.back, "success", msg)
}

func bulkVerb(action string) string {
	if action == "cancel" {
		return "cancelled"
	}
	if action == "terminate" {
		return "terminated"
	}
	if action == "deregister" {
		return "deregistered"
	}
	return "deleted"
}

func bulkPast(action string) string {
	if action == "cancel" {
		return "cancelled"
	}
	return bulkVerb(action)
}

func bulkParameters(h *handler, r *http.Request, action string, ids []string) (int, []string) {
	if action != "delete" {
		return 0, []string{"unknown action " + action}
	}
	done, failed := 0, []string{}
	// DeleteParameters takes at most 10 names per call.
	for len(ids) > 0 {
		batch := ids
		if len(batch) > 10 {
			batch = ids[:10]
		}
		ids = ids[len(batch):]
		out, err := h.Parameters.DeleteMany(r.Context(), &parameters.DeleteParametersInput{Names: batch})
		if err != nil {
			failed = append(failed, batch[0]+": "+errorMessage(err))
			continue
		}
		done += len(out.DeletedParameters)
		for _, name := range out.InvalidParameters {
			failed = append(failed, name+": not found")
		}
	}
	return done, failed
}

func bulkDocuments(h *handler, r *http.Request, action string, ids []string) (int, []string) {
	if action != "delete" {
		return 0, []string{"unknown action " + action}
	}
	done, failed := 0, []string{}
	for _, name := range ids {
		if err := h.Documents.Delete(r.Context(), &documents.DeleteDocumentInput{Name: name}); err != nil {
			failed = append(failed, name+": "+errorMessage(err))
			continue
		}
		done++
	}
	return done, failed
}

func bulkInstances(h *handler, r *http.Request, action string, ids []string) (int, []string) {
	if action != "deregister" {
		return 0, []string{"unknown action " + action}
	}
	done, failed := 0, []string{}
	for _, id := range ids {
		if err := h.Instances.Deregister(r.Context(), &instances.DeregisterManagedInstanceInput{InstanceID: id}); err != nil {
			failed = append(failed, id+": "+errorMessage(err))
			continue
		}
		done++
	}
	return done, failed
}

func bulkActivations(h *handler, r *http.Request, action string, ids []string) (int, []string) {
	if action != "delete" {
		return 0, []string{"unknown action " + action}
	}
	done, failed := 0, []string{}
	for _, id := range ids {
		if err := h.Instances.DeleteActivation(r.Context(), &instances.DeleteActivationInput{ActivationID: id}); err != nil {
			failed = append(failed, id+": "+errorMessage(err))
			continue
		}
		done++
	}
	return done, failed
}

func bulkCommands(h *handler, r *http.Request, action string, ids []string) (int, []string) {
	if action != "cancel" {
		return 0, []string{"unknown action " + action}
	}
	done, failed := 0, []string{}
	for _, id := range ids {
		if err := h.Commands.Cancel(r.Context(), &commands.CancelCommandInput{CommandID: id}); err != nil {
			failed = append(failed, id+": "+errorMessage(err))
			continue
		}
		done++
	}
	return done, failed
}

func bulkSessions(h *handler, r *http.Request, action string, ids []string) (int, []string) {
	if action != "terminate" {
		return 0, []string{"unknown action " + action}
	}
	done, failed := 0, []string{}
	for _, id := range ids {
		if _, err := h.Sessions.Terminate(r.Context(), &sessions.TerminateSessionInput{SessionID: id}); err != nil {
			failed = append(failed, id+": "+errorMessage(err))
			continue
		}
		done++
	}
	return done, failed
}
