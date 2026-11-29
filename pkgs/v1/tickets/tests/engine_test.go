package tests

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

var ctx = context.Background()

func newEngine(t *testing.T) *tickets.Engine {
	t.Helper()
	return tickets.New(memory.New(), tickets.Options{Account: types.Account{Region: "us-east-1", AccountID: "123456789012"}})
}

// fixture creates a workspace with one team (ENG) and returns both.
func fixture(t *testing.T, e *tickets.Engine) (*tickets.Workspace, *tickets.Team) {
	t.Helper()
	ws, err := e.CreateWorkspace(ctx, &tickets.CreateWorkspaceInput{Name: "Acme Corp"})
	require.NoError(t, err)
	team, err := e.CreateTeam(ctx, &tickets.CreateTeamInput{WorkspaceId: ws.Workspace.WorkspaceId, Key: "ENG", Name: "Engineering"})
	require.NoError(t, err)
	return ws.Workspace, team.Team
}

func stateByName(t *testing.T, e *tickets.Engine, teamID, name string) *tickets.WorkflowState {
	t.Helper()
	out, err := e.ListWorkflowStates(ctx, &tickets.ListWorkflowStatesInput{TeamId: teamID})
	require.NoError(t, err)
	for _, s := range out.WorkflowStates {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("state %q not found", name)
	return nil
}

func createIssue(t *testing.T, e *tickets.Engine, in *tickets.CreateIssueInput) *tickets.Issue {
	t.Helper()
	out, err := e.CreateIssue(ctx, in)
	require.NoError(t, err)
	return out.Issue
}

func assertCode(t *testing.T, err error, code string) {
	t.Helper()
	require.Error(t, err)
	assert.Equal(t, code, types.AsError(err).Code(), err.Error())
}

func TestWorkspaceLifecycle(t *testing.T) {
	e := newEngine(t)
	out, err := e.CreateWorkspace(ctx, &tickets.CreateWorkspaceInput{Name: "Acme Corp", Tags: []types.Tag{{Key: "env", Value: "dev"}}})
	require.NoError(t, err)
	ws := out.Workspace
	assert.Equal(t, "acme-corp", ws.UrlKey)
	assert.Equal(t, "arn:aws:tickets:us-east-1:123456789012:workspace/"+ws.WorkspaceId, ws.Arn)

	_, err = e.CreateWorkspace(ctx, &tickets.CreateWorkspaceInput{Name: "Other", UrlKey: "acme-corp"})
	assertCode(t, err, types.ErrConflict)

	tags, err := e.ListTagsForResource(ctx, &tickets.ListTagsForResourceInput{ResourceArn: ws.Arn})
	require.NoError(t, err)
	assert.Equal(t, []types.Tag{{Key: "env", Value: "dev"}}, tags.Tags)

	_, err = e.CreateTeam(ctx, &tickets.CreateTeamInput{WorkspaceId: ws.WorkspaceId, Key: "ENG", Name: "Eng"})
	require.NoError(t, err)
	assertCode(t, e.DeleteWorkspace(ctx, &tickets.GetWorkspaceInput{WorkspaceId: ws.WorkspaceId}), types.ErrConflict)

	_, err = e.GetWorkspace(ctx, &tickets.GetWorkspaceInput{WorkspaceId: "ws-missing"})
	assertCode(t, err, types.ErrResourceNotFound)
}

func TestClientTokenIdempotency(t *testing.T) {
	e := newEngine(t)
	in := &tickets.CreateWorkspaceInput{Name: "Acme", ClientToken: "tok-1"}
	a, err := e.CreateWorkspace(ctx, in)
	require.NoError(t, err)
	b, err := e.CreateWorkspace(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, a.Workspace.WorkspaceId, b.Workspace.WorkspaceId)

	_, err = e.CreateWorkspace(ctx, &tickets.CreateWorkspaceInput{Name: "Different", ClientToken: "tok-1"})
	assertCode(t, err, types.ErrConflict)
	list, err := e.ListWorkspaces(ctx, &tickets.ListInput{})
	require.NoError(t, err)
	assert.Len(t, list.Workspaces, 1)
}

func TestTeamDefaultsAndValidation(t *testing.T) {
	e := newEngine(t)
	ws, team := fixture(t, e)
	states, err := e.ListWorkflowStates(ctx, &tickets.ListWorkflowStatesInput{TeamId: team.TeamId})
	require.NoError(t, err)
	var names []string
	for _, s := range states.WorkflowStates {
		names = append(names, s.Name)
	}
	assert.Equal(t, []string{"Backlog", "Todo", "In Progress", "In Review", "Done", "Canceled", "Duplicate"}, names)
	assert.Equal(t, stateByName(t, e, team.TeamId, "Todo").StateId, team.DefaultStateId)

	_, err = e.CreateTeam(ctx, &tickets.CreateTeamInput{WorkspaceId: ws.WorkspaceId, Key: "ENG", Name: "Dup"})
	assertCode(t, err, types.ErrConflict)
	_, err = e.CreateTeam(ctx, &tickets.CreateTeamInput{WorkspaceId: ws.WorkspaceId, Key: "eng", Name: "Lower"})
	assertCode(t, err, types.ErrValidation)

	assertCode(t, e.DeleteWorkflowState(ctx, &tickets.DeleteWorkflowStateInput{StateId: team.DefaultStateId}), types.ErrConflict)
	assertCode(t, e.DeleteWorkflowState(ctx, &tickets.DeleteWorkflowStateInput{StateId: stateByName(t, e, team.TeamId, "Done").StateId}), types.ErrConflict)
	require.NoError(t, e.DeleteWorkflowState(ctx, &tickets.DeleteWorkflowStateInput{StateId: stateByName(t, e, team.TeamId, "In Review").StateId}))
}

func TestIssueIdentifiersAndStateTimestamps(t *testing.T) {
	e := newEngine(t)
	_, team := fixture(t, e)
	a := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "First"})
	b := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Second", Priority: tickets.PriorityHigh})
	assert.Equal(t, "ENG-1", a.Identifier)
	assert.Equal(t, "ENG-2", b.Identifier)
	assert.Equal(t, tickets.StateUnstarted, a.StateType)
	assert.Equal(t, tickets.PriorityNone, a.Priority)

	got, err := e.GetIssue(ctx, &tickets.GetIssueInput{IssueId: "eng-2"})
	require.NoError(t, err)
	assert.Equal(t, b.IssueId, got.Issue.IssueId)

	inProgress := stateByName(t, e, team.TeamId, "In Progress").StateId
	upd, err := e.UpdateIssue(ctx, &tickets.UpdateIssueInput{IssueId: "ENG-1", StateId: &inProgress})
	require.NoError(t, err)
	assert.NotNil(t, upd.Issue.StartedAt)
	assert.Nil(t, upd.Issue.CompletedAt)
	done := stateByName(t, e, team.TeamId, "Done").StateId
	upd, err = e.UpdateIssue(ctx, &tickets.UpdateIssueInput{IssueId: "ENG-1", StateId: &done})
	require.NoError(t, err)
	assert.NotNil(t, upd.Issue.CompletedAt)
	assert.Equal(t, tickets.StateCompleted, upd.Issue.StateType)

	events, err := e.ListIssueEvents(ctx, &tickets.ListIssueEventsInput{IssueId: "ENG-1"})
	require.NoError(t, err)
	require.Len(t, events.Events, 3)
	assert.Equal(t, tickets.EventCreated, events.Events[0].Type)
	assert.Equal(t, "StateId", events.Events[2].Field)
	assert.Equal(t, inProgress, events.Events[2].FromValue)
	assert.Equal(t, done, events.Events[2].ToValue)

	other, err := e.CreateTeam(ctx, &tickets.CreateTeamInput{WorkspaceId: team.WorkspaceId, Key: "OPS", Name: "Ops"})
	require.NoError(t, err)
	foreign := other.Team.DefaultStateId
	_, err = e.UpdateIssue(ctx, &tickets.UpdateIssueInput{IssueId: "ENG-2", StateId: &foreign})
	assertCode(t, err, types.ErrValidation)
}

func TestMoveIssueToAnotherTeam(t *testing.T) {
	e := newEngine(t)
	ws, team := fixture(t, e)
	ops, err := e.CreateTeam(ctx, &tickets.CreateTeamInput{WorkspaceId: ws.WorkspaceId, Key: "OPS", Name: "Ops"})
	require.NoError(t, err)
	started := stateByName(t, e, team.TeamId, "In Progress").StateId
	is := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Move me", StateId: started})

	opsID := ops.Team.TeamId
	moved, err := e.UpdateIssue(ctx, &tickets.UpdateIssueInput{IssueId: is.IssueId, TeamId: &opsID})
	require.NoError(t, err)
	assert.Equal(t, "OPS-1", moved.Issue.Identifier)
	assert.Equal(t, tickets.StateStarted, moved.Issue.StateType)
	assert.Equal(t, stateByName(t, e, opsID, "In Progress").StateId, moved.Issue.StateId)

	old, err := e.GetIssue(ctx, &tickets.GetIssueInput{IssueId: "ENG-1"})
	require.NoError(t, err, "previous identifiers keep resolving")
	assert.Equal(t, is.IssueId, old.Issue.IssueId)
}

func TestSubIssuesRejectCycles(t *testing.T) {
	e := newEngine(t)
	_, team := fixture(t, e)
	parent := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Parent"})
	child := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Child", ParentId: parent.Identifier})
	assert.Equal(t, parent.IssueId, child.ParentId)
	grandchild := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Grandchild", ParentId: child.IssueId})

	_, err := e.UpdateIssue(ctx, &tickets.UpdateIssueInput{IssueId: parent.IssueId, ParentId: &grandchild.IssueId})
	assertCode(t, err, types.ErrConflict)

	subs, err := e.ListIssues(ctx, &tickets.ListIssuesInput{WorkspaceId: team.WorkspaceId, Filter: &tickets.IssueFilter{ParentId: parent.Identifier}})
	require.NoError(t, err)
	require.Len(t, subs.Issues, 1)
	assert.Equal(t, child.IssueId, subs.Issues[0].IssueId)

	require.NoError(t, e.DeleteIssue(ctx, &tickets.GetIssueInput{IssueId: child.IssueId}))
	got, err := e.GetIssue(ctx, &tickets.GetIssueInput{IssueId: grandchild.IssueId})
	require.NoError(t, err)
	assert.Empty(t, got.Issue.ParentId, "sub-issues of a deleted issue become top-level")
}

func TestListIssuesFiltersSortingAndPagination(t *testing.T) {
	e := newEngine(t)
	ws, team := fixture(t, e)
	alice, err := e.CreateMember(ctx, &tickets.CreateMemberInput{WorkspaceId: ws.WorkspaceId, Email: "alice@example.com"})
	require.NoError(t, err)
	bug, err := e.CreateLabel(ctx, &tickets.CreateLabelInput{WorkspaceId: ws.WorkspaceId, Name: "Bug", Color: "#eb5757"})
	require.NoError(t, err)

	createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Login fails", Priority: tickets.PriorityUrgent, LabelIds: []string{bug.Label.LabelId}, AssigneeId: alice.Member.MemberId})
	createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Dark mode", Priority: tickets.PriorityLow})
	createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Crash on save", Priority: tickets.PriorityHigh, LabelIds: []string{bug.Label.LabelId}, DueDate: "2026-01-10"})
	archived := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Old bug", LabelIds: []string{bug.Label.LabelId}})
	_, err = e.ArchiveIssue(ctx, &tickets.GetIssueInput{IssueId: archived.IssueId})
	require.NoError(t, err)

	list := func(in *tickets.ListIssuesInput) []string {
		in.WorkspaceId = ws.WorkspaceId
		out, err := e.ListIssues(ctx, in)
		require.NoError(t, err)
		var titles []string
		for _, is := range out.Issues {
			titles = append(titles, is.Title)
		}
		return titles
	}
	assert.Equal(t, []string{"Login fails", "Crash on save", "Dark mode"}, list(&tickets.ListIssuesInput{SortBy: tickets.SortPriority}))
	assert.ElementsMatch(t, []string{"Login fails", "Crash on save"}, list(&tickets.ListIssuesInput{Filter: &tickets.IssueFilter{LabelIds: []string{bug.Label.LabelId}}}))
	assert.ElementsMatch(t, []string{"Login fails", "Crash on save", "Old bug"}, list(&tickets.ListIssuesInput{IncludeArchived: true, Filter: &tickets.IssueFilter{LabelIds: []string{bug.Label.LabelId}}}))
	assert.Equal(t, []string{"Login fails"}, list(&tickets.ListIssuesInput{Filter: &tickets.IssueFilter{AssigneeIds: []string{alice.Member.MemberId}}}))
	unassigned := false
	assert.ElementsMatch(t, []string{"Dark mode", "Crash on save"}, list(&tickets.ListIssuesInput{Filter: &tickets.IssueFilter{Assigned: &unassigned}}))
	assert.Equal(t, []string{"Crash on save"}, list(&tickets.ListIssuesInput{Query: "CRASH"}))
	assert.Equal(t, []string{"Crash on save"}, list(&tickets.ListIssuesInput{Query: "eng-3"}))
	assert.Equal(t, "Crash on save", list(&tickets.ListIssuesInput{SortBy: tickets.SortDueDate})[0], "issues with a due date sort first")

	page1, err := e.ListIssues(ctx, &tickets.ListIssuesInput{WorkspaceId: ws.WorkspaceId, ListInput: tickets.ListInput{MaxResults: 2}})
	require.NoError(t, err)
	require.Len(t, page1.Issues, 2)
	require.NotEmpty(t, page1.NextToken)
	page2, err := e.ListIssues(ctx, &tickets.ListIssuesInput{WorkspaceId: ws.WorkspaceId, ListInput: tickets.ListInput{MaxResults: 2, NextToken: page1.NextToken}})
	require.NoError(t, err)
	assert.Len(t, page2.Issues, 1)
	assert.Empty(t, page2.NextToken)

	_, err = e.ListIssues(ctx, &tickets.ListIssuesInput{WorkspaceId: ws.WorkspaceId, ListInput: tickets.ListInput{NextToken: "garbage"}})
	assertCode(t, err, types.ErrValidation)
	_, err = e.ListIssues(ctx, &tickets.ListIssuesInput{WorkspaceId: ws.WorkspaceId, SortBy: "NOPE"})
	assertCode(t, err, types.ErrValidation)
}

func TestIdentifiersAreScopedToWorkspaces(t *testing.T) {
	e := newEngine(t)
	_, teamA := fixture(t, e)
	wsB, err := e.CreateWorkspace(ctx, &tickets.CreateWorkspaceInput{Name: "Other Corp"})
	require.NoError(t, err)
	teamB, err := e.CreateTeam(ctx, &tickets.CreateTeamInput{WorkspaceId: wsB.Workspace.WorkspaceId, Key: "ENG", Name: "Eng"})
	require.NoError(t, err)
	a := createIssue(t, e, &tickets.CreateIssueInput{TeamId: teamA.TeamId, Title: "A"})
	b := createIssue(t, e, &tickets.CreateIssueInput{TeamId: teamB.Team.TeamId, Title: "B"})
	assert.Equal(t, "ENG-1", a.Identifier)
	assert.Equal(t, "ENG-1", b.Identifier, "every workspace numbers its own teams")

	_, err = e.GetIssue(ctx, &tickets.GetIssueInput{IssueId: "ENG-1"})
	assertCode(t, err, types.ErrValidation)
	got, err := e.GetIssue(ctx, &tickets.GetIssueInput{IssueId: "ENG-1", WorkspaceId: wsB.Workspace.WorkspaceId})
	require.NoError(t, err)
	assert.Equal(t, b.IssueId, got.Issue.IssueId)

	// Sub-issues and relations resolve identifiers in the issue's own workspace.
	child := createIssue(t, e, &tickets.CreateIssueInput{TeamId: teamB.Team.TeamId, Title: "child", ParentId: "ENG-1"})
	assert.Equal(t, b.IssueId, child.ParentId)
	rel, err := e.CreateIssueRelation(ctx, &tickets.CreateIssueRelationInput{IssueId: child.IssueId, RelatedIssueId: "ENG-1", Type: tickets.RelationRelated})
	require.NoError(t, err)
	assert.Equal(t, b.IssueId, rel.IssueRelation.RelatedIssueId)

	require.NoError(t, e.DeleteIssue(ctx, &tickets.GetIssueInput{IssueId: a.IssueId}))
	got, err = e.GetIssue(ctx, &tickets.GetIssueInput{IssueId: "ENG-1"})
	require.NoError(t, err, "unambiguous again once the other ENG-1 is deleted")
	assert.Equal(t, b.IssueId, got.Issue.IssueId)
}
