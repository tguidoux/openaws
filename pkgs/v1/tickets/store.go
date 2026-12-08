package tickets

import (
	"errors"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// Primary buckets, keyed by resource ID.
const (
	bWorkspaces   = "tickets_workspaces"
	bMembers      = "tickets_members"
	bTeams        = "tickets_teams"
	bStates       = "tickets_states"
	bLabels       = "tickets_labels"
	bIssues       = "tickets_issues"
	bRelations    = "tickets_relations"
	bComments     = "tickets_comments"
	bProjects     = "tickets_projects"
	bMilestones   = "tickets_milestones"
	bCycles       = "tickets_cycles"
	bWebhooks     = "tickets_webhooks"
	bTags         = "tickets_tags"
	bClientTokens = "tickets_client_tokens"
	// bActivity is keyed "<issueId>/<sortable time>-<eventId>".
	bActivity = "tickets_activity"
	// bDeliveries is keyed "<webhookId>/<sortable time>-<deliveryId>".
	bDeliveries = "tickets_deliveries"
	// bOutbox is keyed "<deliveryId>" and holds the delivery key of every
	// delivery still to attempt.
	bOutbox = "tickets_outbox"
	// bDue indexes pending deliveries by their next attempt, keyed
	// "<sortable time>\x00<deliveryId>" -> delivery key, so the dispatcher
	// scans only the deliveries that are due instead of the whole outbox.
	bDue = "tickets_due"
	// bIndex holds secondary indexes: "<name>/<scope>/<id>" -> id.
	bIndex = "tickets_idx"
	// bUnique holds unique constraints: "<name>\x00<scope>\x00<value>" -> id.
	bUnique = "tickets_uniq"
	// bCounters holds global counters (e.g. ordering sequence).
	bCounters = "tickets_counters"
)

// Secondary index names.
const (
	idxWorkspaces      = "workspaces"
	idxWsMembers       = "ws_members"
	idxWsTeams         = "ws_teams"
	idxWsLabels        = "ws_labels"
	idxWsProjects      = "ws_projects"
	idxWsWebhooks      = "ws_webhooks"
	idxWsIssues        = "ws_issues"
	idxTeamStates      = "team_states"
	idxTeamCycles      = "team_cycles"
	idxTeamIssues      = "team_issues"
	idxStateIssues     = "state_issues"
	idxLabelIssues     = "label_issues"
	idxProjectIssues   = "project_issues"
	idxMilestoneIssues = "milestone_issues"
	idxCycleIssues     = "cycle_issues"
	idxAssigneeIssues  = "assignee_issues"
	idxChildIssues     = "child_issues"
	idxIssueRelations  = "issue_relations"
	idxIssueComments   = "issue_comments"
	idxProjectMiles    = "project_milestones"
	// idxIdentifiers maps an identifier (in any workspace) to its issues.
	idxIdentifiers = "identifiers"
)

// Unique constraint names.
const (
	uniqUrlKey     = "ws_urlkey"
	uniqEmail      = "member_email"
	uniqPrincipal  = "member_principal"
	uniqTeamKey    = "team_key"
	uniqIdentifier = "issue_identifier"
	uniqLabelName  = "label_name"
	uniqStateName  = "state_name"
	uniqCycleNum   = "cycle_number"
)

func getJSON[T any](r kv.Reader, bucket, id, kind string) (*T, error) {
	if id == "" {
		return nil, types.NewValidationError("%sId is required", kind)
	}
	v := new(T)
	err := kv.GetJSON(r, bucket, id, v)
	if errors.Is(err, kv.ErrNotFound) {
		return nil, types.NewNotFound(kind, id)
	}
	if err != nil {
		return nil, err
	}
	return v, nil
}

func getWorkspace(r kv.Reader, id string) (*Workspace, error) {
	return getJSON[Workspace](r, bWorkspaces, id, "Workspace")
}

func getMember(r kv.Reader, id string) (*Member, error) {
	return getJSON[Member](r, bMembers, id, "Member")
}

func getTeam(r kv.Reader, id string) (*Team, error) {
	return getJSON[Team](r, bTeams, id, "Team")
}

func getState(r kv.Reader, id string) (*WorkflowState, error) {
	return getJSON[WorkflowState](r, bStates, id, "WorkflowState")
}

func getLabel(r kv.Reader, id string) (*Label, error) {
	return getJSON[Label](r, bLabels, id, "Label")
}

func getIssueByID(r kv.Reader, id string) (*Issue, error) {
	return getJSON[Issue](r, bIssues, id, "Issue")
}

func getRelation(r kv.Reader, id string) (*IssueRelation, error) {
	return getJSON[IssueRelation](r, bRelations, id, "IssueRelation")
}

func getComment(r kv.Reader, id string) (*Comment, error) {
	return getJSON[Comment](r, bComments, id, "Comment")
}

func getProject(r kv.Reader, id string) (*Project, error) {
	return getJSON[Project](r, bProjects, id, "Project")
}

func getMilestone(r kv.Reader, id string) (*Milestone, error) {
	return getJSON[Milestone](r, bMilestones, id, "ProjectMilestone")
}

func getCycle(r kv.Reader, id string) (*Cycle, error) {
	return getJSON[Cycle](r, bCycles, id, "Cycle")
}

func getWebhook(r kv.Reader, id string) (*Webhook, error) {
	return getJSON[Webhook](r, bWebhooks, id, "Webhook")
}

func idxKey(name, scope, id string) string {
	return name + "/" + scope + "/" + id
}

func idxPut(tx kv.Tx, name, scope, id string) error {
	return tx.Put(bIndex, idxKey(name, scope, id), []byte(id))
}

func idxDelete(tx kv.Tx, name, scope, id string) error {
	return tx.Delete(bIndex, idxKey(name, scope, id))
}

// idxList returns the IDs indexed under name/scope, in key order.
func idxList(r kv.Reader, name, scope string) ([]string, error) {
	entries, err := r.List(bIndex, name+"/"+scope+"/")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, string(e.Value))
	}
	return out, nil
}

// idxCount returns the number of IDs indexed under name/scope.
func idxCount(r kv.Reader, name, scope string) (int, error) {
	entries, err := r.List(bIndex, name+"/"+scope+"/")
	return len(entries), err
}

// loadAll loads every resource whose ID is indexed under name/scope.
func loadAll[T any](r kv.Reader, bucket, name, scope, kind string) ([]*T, error) {
	ids, err := idxList(r, name, scope)
	if err != nil {
		return nil, err
	}
	out := make([]*T, 0, len(ids))
	for _, id := range ids {
		v, err := getJSON[T](r, bucket, id, kind)
		if types.IsCode(err, types.ErrResourceNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

func uniqKey(name, scope, value string) string {
	return name + "\x00" + scope + "\x00" + value
}

func uniqGet(r kv.Reader, name, scope, value string) (string, error) {
	v, err := r.Get(bUnique, uniqKey(name, scope, value))
	if err != nil {
		return "", err
	}
	return string(v), nil
}

// uniqClaim reserves value for id; it fails with a ConflictException when
// another resource holds it.
func uniqClaim(tx kv.Tx, name, scope, value, id, what string) error {
	existing, err := uniqGet(tx, name, scope, value)
	switch {
	case err == nil && existing != id:
		return types.NewConflict("%s %q is already in use", what, value)
	case err == nil:
		return nil
	case !errors.Is(err, kv.ErrNotFound):
		return err
	}
	return tx.Put(bUnique, uniqKey(name, scope, value), []byte(id))
}

func uniqRelease(tx kv.Tx, name, scope, value string) error {
	if value == "" {
		return nil
	}
	return tx.Delete(bUnique, uniqKey(name, scope, value))
}

func lower(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
