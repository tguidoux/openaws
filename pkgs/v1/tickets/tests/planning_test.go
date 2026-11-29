package tests

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

func TestProjectsMilestonesAndProgress(t *testing.T) {
	e := newEngine(t)
	ws, team := fixture(t, e)
	p, err := e.CreateProject(ctx, &tickets.CreateProjectInput{WorkspaceId: ws.WorkspaceId, Name: "Launch", TargetDate: "2026-12-01"})
	require.NoError(t, err)
	assert.Equal(t, tickets.ProjectPlanned, p.Project.State)
	ms, err := e.CreateProjectMilestone(ctx, &tickets.CreateProjectMilestoneInput{ProjectId: p.Project.ProjectId, Name: "Beta"})
	require.NoError(t, err)

	est := 3
	a := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "A", MilestoneId: ms.ProjectMilestone.MilestoneId, Estimate: &est})
	assert.Equal(t, p.Project.ProjectId, a.ProjectId, "a milestone implies its project")
	createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "B", ProjectId: p.Project.ProjectId})
	canceled := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "C", ProjectId: p.Project.ProjectId})
	done := stateByName(t, e, team.TeamId, "Done").StateId
	cancel := stateByName(t, e, team.TeamId, "Canceled").StateId
	_, err = e.UpdateIssue(ctx, &tickets.UpdateIssueInput{IssueId: a.IssueId, StateId: &done})
	require.NoError(t, err)
	_, err = e.UpdateIssue(ctx, &tickets.UpdateIssueInput{IssueId: canceled.IssueId, StateId: &cancel})
	require.NoError(t, err)

	got, err := e.GetProject(ctx, &tickets.GetProjectInput{ProjectId: p.Project.ProjectId})
	require.NoError(t, err)
	assert.Equal(t, []string{team.TeamId}, got.Project.TeamIds, "the team of an added issue joins the project")
	assert.Equal(t, 2, got.Project.Progress.Total)
	assert.Equal(t, 1, got.Project.Progress.Completed)
	assert.Equal(t, 1, got.Project.Progress.Canceled)
	assert.Equal(t, 50.0, got.Project.Progress.Percent)
	assert.Equal(t, 3, got.Project.Progress.ScopeDone)

	completed := tickets.ProjectCompleted
	upd, err := e.UpdateProject(ctx, &tickets.UpdateProjectInput{ProjectId: p.Project.ProjectId, State: &completed})
	require.NoError(t, err)
	assert.NotNil(t, upd.Project.CompletedAt)

	_, err = e.UpdateProject(ctx, &tickets.UpdateProjectInput{ProjectId: p.Project.ProjectId, StartDate: ptr("2027-01-01")})
	assertCode(t, err, types.ErrValidation)

	require.NoError(t, e.DeleteProject(ctx, &tickets.GetProjectInput{ProjectId: p.Project.ProjectId}))
	is, err := e.GetIssue(ctx, &tickets.GetIssueInput{IssueId: a.IssueId})
	require.NoError(t, err)
	assert.Empty(t, is.Issue.ProjectId)
	assert.Empty(t, is.Issue.MilestoneId)
}

func TestCyclesRolloverAndOverlap(t *testing.T) {
	e := newEngine(t)
	_, team := fixture(t, e)
	start := time.Now().Add(-24 * time.Hour)
	c1, err := e.CreateCycle(ctx, &tickets.CreateCycleInput{TeamId: team.TeamId, StartsAt: types.NewTimestamp(start), EndsAt: types.NewTimestamp(start.Add(14 * 24 * time.Hour))})
	require.NoError(t, err)
	assert.Equal(t, 1, c1.Cycle.Number)
	assert.Equal(t, tickets.CycleActive, c1.Cycle.Status)

	_, err = e.CreateCycle(ctx, &tickets.CreateCycleInput{TeamId: team.TeamId, StartsAt: types.NewTimestamp(start.Add(time.Hour)), EndsAt: types.NewTimestamp(start.Add(48 * time.Hour))})
	assertCode(t, err, types.ErrConflict)

	next := start.Add(14 * 24 * time.Hour)
	c2, err := e.CreateCycle(ctx, &tickets.CreateCycleInput{TeamId: team.TeamId, StartsAt: types.NewTimestamp(next), EndsAt: types.NewTimestamp(next.Add(14 * 24 * time.Hour))})
	require.NoError(t, err)
	assert.Equal(t, 2, c2.Cycle.Number)
	assert.Equal(t, tickets.CycleUpcoming, c2.Cycle.Status)

	finished := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Finished", CycleId: c1.Cycle.CycleId})
	open := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Open", CycleId: c1.Cycle.CycleId})
	done := stateByName(t, e, team.TeamId, "Done").StateId
	_, err = e.UpdateIssue(ctx, &tickets.UpdateIssueInput{IssueId: finished.IssueId, StateId: &done})
	require.NoError(t, err)

	res, err := e.CompleteCycle(ctx, &tickets.CompleteCycleInput{CycleId: c1.Cycle.CycleId, RolloverCycleId: c2.Cycle.CycleId})
	require.NoError(t, err)
	assert.Equal(t, []string{open.IssueId}, res.RolledOverIssueIds)
	assert.Equal(t, tickets.CycleCompleted, res.Cycle.Status)
	assert.Equal(t, 1, res.Cycle.Progress.Completed)

	moved, err := e.GetIssue(ctx, &tickets.GetIssueInput{IssueId: open.IssueId})
	require.NoError(t, err)
	assert.Equal(t, c2.Cycle.CycleId, moved.Issue.CycleId)

	_, err = e.CompleteCycle(ctx, &tickets.CompleteCycleInput{CycleId: c1.Cycle.CycleId})
	assertCode(t, err, types.ErrConflict)
	_, err = e.UpdateIssue(ctx, &tickets.UpdateIssueInput{IssueId: open.IssueId, CycleId: &c1.Cycle.CycleId})
	assertCode(t, err, types.ErrValidation)
}

func TestRelationsAndComments(t *testing.T) {
	e := newEngine(t)
	_, team := fixture(t, e)
	a := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "A"})
	b := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "B"})

	rel, err := e.CreateIssueRelation(ctx, &tickets.CreateIssueRelationInput{IssueId: b.Identifier, RelatedIssueId: a.Identifier, Type: tickets.RelationBlockedBy})
	require.NoError(t, err)
	assert.Equal(t, a.IssueId, rel.IssueRelation.IssueId, "BLOCKED_BY is stored as BLOCKS from the other side")
	assert.Equal(t, tickets.RelationBlocks, rel.IssueRelation.Type)

	_, err = e.CreateIssueRelation(ctx, &tickets.CreateIssueRelationInput{IssueId: a.IssueId, RelatedIssueId: b.IssueId, Type: tickets.RelationRelated})
	assertCode(t, err, types.ErrConflict)
	_, err = e.CreateIssueRelation(ctx, &tickets.CreateIssueRelationInput{IssueId: a.IssueId, RelatedIssueId: a.IssueId, Type: tickets.RelationRelated})
	assertCode(t, err, types.ErrValidation)

	fromB, err := e.ListIssueRelations(ctx, &tickets.ListIssueRelationsInput{IssueId: b.IssueId})
	require.NoError(t, err)
	require.Len(t, fromB.Relations, 1)
	assert.Equal(t, tickets.RelationBlockedBy, fromB.Relations[0].Type)
	assert.Equal(t, a.IssueId, fromB.Relations[0].RelatedIssueId)

	c, err := e.CreateComment(ctx, &tickets.CreateCommentInput{IssueId: a.IssueId, Body: "Looking into it"})
	require.NoError(t, err)
	reply, err := e.CreateComment(ctx, &tickets.CreateCommentInput{IssueId: a.IssueId, Body: "Thanks", ParentId: c.Comment.CommentId})
	require.NoError(t, err)
	nested, err := e.CreateComment(ctx, &tickets.CreateCommentInput{IssueId: a.IssueId, Body: "Nested", ParentId: reply.Comment.CommentId})
	require.NoError(t, err)
	assert.Equal(t, c.Comment.CommentId, nested.Comment.ParentId, "replies are flattened to one thread level")

	edited, err := e.UpdateComment(ctx, &tickets.UpdateCommentInput{CommentId: c.Comment.CommentId, Body: "Fixed"})
	require.NoError(t, err)
	assert.NotNil(t, edited.Comment.EditedAt)

	require.NoError(t, e.DeleteComment(ctx, &tickets.DeleteCommentInput{CommentId: c.Comment.CommentId}))
	list, err := e.ListComments(ctx, &tickets.ListCommentsInput{IssueId: a.IssueId})
	require.NoError(t, err)
	assert.Empty(t, list.Comments, "deleting a comment deletes its replies")

	require.NoError(t, e.DeleteIssue(ctx, &tickets.GetIssueInput{IssueId: a.IssueId}))
	fromB, err = e.ListIssueRelations(ctx, &tickets.ListIssueRelationsInput{IssueId: b.IssueId})
	require.NoError(t, err)
	assert.Empty(t, fromB.Relations)
}

func TestMembersRolesAndActor(t *testing.T) {
	e := newEngine(t)
	ws, team := fixture(t, e)
	admin, err := e.CreateMember(ctx, &tickets.CreateMemberInput{WorkspaceId: ws.WorkspaceId, Email: "Admin@Example.com", Role: tickets.RoleAdmin, Principal: "AKIAADMIN"})
	require.NoError(t, err)
	assert.Equal(t, "admin@example.com", admin.Member.Email)
	guest, err := e.CreateMember(ctx, &tickets.CreateMemberInput{WorkspaceId: ws.WorkspaceId, Email: "guest@example.com", Role: tickets.RoleGuest, Principal: "AKIAGUEST"})
	require.NoError(t, err)
	_, err = e.CreateMember(ctx, &tickets.CreateMemberInput{WorkspaceId: ws.WorkspaceId, Email: "admin@example.com"})
	assertCode(t, err, types.ErrConflict)

	asAdmin := types.WithCaller(ctx, types.Caller{AccessKeyID: "AKIAADMIN"})
	asGuest := types.WithCaller(ctx, types.Caller{AccessKeyID: "AKIAGUEST"})

	is, err := e.CreateIssue(asGuest, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Guest report"})
	require.NoError(t, err, "guests can file issues")
	assert.Equal(t, guest.Member.MemberId, is.Issue.CreatorId)

	_, err = e.CreateLabel(asGuest, &tickets.CreateLabelInput{WorkspaceId: ws.WorkspaceId, Name: "x"})
	assertCode(t, err, types.ErrAccessDenied)
	_, err = e.CreateMember(asGuest, &tickets.CreateMemberInput{WorkspaceId: ws.WorkspaceId, Email: "x@example.com"})
	assertCode(t, err, types.ErrAccessDenied)

	c, err := e.CreateComment(asGuest, &tickets.CreateCommentInput{IssueId: is.Issue.IssueId, Body: "mine"})
	require.NoError(t, err)
	_, err = e.UpdateComment(asAdmin, &tickets.UpdateCommentInput{CommentId: c.Comment.CommentId, Body: "moderated"})
	require.NoError(t, err, "admins can edit any comment")

	_, err = e.UpdateIssue(ctx, &tickets.UpdateIssueInput{IssueId: is.Issue.IssueId, AssigneeId: &guest.Member.MemberId})
	require.NoError(t, err)
	inactive := false
	_, err = e.UpdateMember(asAdmin, &tickets.UpdateMemberInput{MemberId: guest.Member.MemberId, Active: &inactive})
	require.NoError(t, err)
	_, err = e.CreateIssue(asGuest, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "blocked"})
	assertCode(t, err, types.ErrAccessDenied)

	require.NoError(t, e.DeleteMember(asAdmin, &tickets.GetMemberInput{MemberId: guest.Member.MemberId}))
	got, err := e.GetIssue(ctx, &tickets.GetIssueInput{IssueId: is.Issue.IssueId})
	require.NoError(t, err)
	assert.Empty(t, got.Issue.AssigneeId, "issues of a deleted member are unassigned")
}

func TestLabelsDeleteDetachesIssues(t *testing.T) {
	e := newEngine(t)
	ws, team := fixture(t, e)
	l, err := e.CreateLabel(ctx, &tickets.CreateLabelInput{WorkspaceId: ws.WorkspaceId, TeamId: team.TeamId, Name: "Frontend"})
	require.NoError(t, err)
	_, err = e.CreateLabel(ctx, &tickets.CreateLabelInput{WorkspaceId: ws.WorkspaceId, TeamId: team.TeamId, Name: "frontend"})
	assertCode(t, err, types.ErrConflict)
	is := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Button", LabelIds: []string{l.Label.LabelId}})

	ops, err := e.CreateTeam(ctx, &tickets.CreateTeamInput{WorkspaceId: ws.WorkspaceId, Key: "OPS", Name: "Ops"})
	require.NoError(t, err)
	_, err = e.CreateIssue(ctx, &tickets.CreateIssueInput{TeamId: ops.Team.TeamId, Title: "x", LabelIds: []string{l.Label.LabelId}})
	assertCode(t, err, types.ErrValidation)

	require.NoError(t, e.DeleteLabel(ctx, &tickets.DeleteLabelInput{LabelId: l.Label.LabelId}))
	got, err := e.GetIssue(ctx, &tickets.GetIssueInput{IssueId: is.IssueId})
	require.NoError(t, err)
	assert.Empty(t, got.Issue.LabelIds)
}

func TestTagsAndBatchUpdate(t *testing.T) {
	e := newEngine(t)
	_, team := fixture(t, e)
	is := createIssue(t, e, &tickets.CreateIssueInput{TeamId: team.TeamId, Title: "Tagged"})
	require.NoError(t, e.TagResource(ctx, &tickets.TagResourceInput{ResourceArn: is.Arn, Tags: []types.Tag{{Key: "b", Value: "2"}, {Key: "a", Value: "1"}}}))
	require.NoError(t, e.UntagResource(ctx, &tickets.UntagResourceInput{ResourceArn: is.Arn, TagKeys: []string{"b"}}))
	tags, err := e.ListTagsForResource(ctx, &tickets.ListTagsForResourceInput{ResourceArn: is.Arn})
	require.NoError(t, err)
	assert.Equal(t, []types.Tag{{Key: "a", Value: "1"}}, tags.Tags)
	assertCode(t, e.TagResource(ctx, &tickets.TagResourceInput{ResourceArn: is.Arn, Tags: []types.Tag{{Key: "aws:x", Value: "1"}}}), types.ErrValidation)
	assertCode(t, e.TagResource(ctx, &tickets.TagResourceInput{ResourceArn: "arn:aws:tickets:eu-west-1:123456789012:issue/" + is.IssueId, Tags: []types.Tag{{Key: "a"}}}), types.ErrResourceNotFound)

	high := tickets.PriorityHigh
	out, err := e.BatchUpdateIssues(ctx, &tickets.BatchUpdateIssuesInput{IssueIds: []string{is.Identifier, "ENG-404"}, Update: tickets.UpdateIssueInput{Priority: &high}})
	require.NoError(t, err)
	require.Len(t, out.Successful, 1)
	assert.Equal(t, tickets.PriorityHigh, out.Successful[0].Priority)
	require.Len(t, out.Failed, 1)
	assert.Equal(t, "ENG-404", out.Failed[0].Id)
	assert.Equal(t, types.ErrResourceNotFound, out.Failed[0].Code)
}

func ptr[T any](v T) *T { return &v }
