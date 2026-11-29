package handlers

import (
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
)

// registerActions registers every OpenTickets action. Inputs and outputs
// are the engine's types, so the wire shapes are defined once in
// pkgs/v1/tickets (and documented in docs/tickets/api-reference.md).
func registerActions(h *Handler, e *tickets.Engine) {
	// Workspaces
	register(h, "CreateWorkspace", e.CreateWorkspace)
	register(h, "GetWorkspace", e.GetWorkspace)
	register(h, "UpdateWorkspace", e.UpdateWorkspace)
	registerNoOutput(h, "DeleteWorkspace", e.DeleteWorkspace)
	register(h, "ListWorkspaces", e.ListWorkspaces)

	// Members
	register(h, "CreateMember", e.CreateMember)
	register(h, "GetMember", e.GetMember)
	register(h, "UpdateMember", e.UpdateMember)
	registerNoOutput(h, "DeleteMember", e.DeleteMember)
	register(h, "ListMembers", e.ListMembers)

	// Teams
	register(h, "CreateTeam", e.CreateTeam)
	register(h, "GetTeam", e.GetTeam)
	register(h, "UpdateTeam", e.UpdateTeam)
	registerNoOutput(h, "DeleteTeam", e.DeleteTeam)
	register(h, "ListTeams", e.ListTeams)
	register(h, "AddTeamMember", e.AddTeamMember)
	register(h, "RemoveTeamMember", e.RemoveTeamMember)

	// Workflow states
	register(h, "CreateWorkflowState", e.CreateWorkflowState)
	register(h, "UpdateWorkflowState", e.UpdateWorkflowState)
	registerNoOutput(h, "DeleteWorkflowState", e.DeleteWorkflowState)
	register(h, "ListWorkflowStates", e.ListWorkflowStates)

	// Labels
	register(h, "CreateLabel", e.CreateLabel)
	register(h, "UpdateLabel", e.UpdateLabel)
	registerNoOutput(h, "DeleteLabel", e.DeleteLabel)
	register(h, "ListLabels", e.ListLabels)

	// Issues
	register(h, "CreateIssue", e.CreateIssue)
	register(h, "GetIssue", e.GetIssue)
	register(h, "UpdateIssue", e.UpdateIssue)
	registerNoOutput(h, "DeleteIssue", e.DeleteIssue)
	register(h, "ArchiveIssue", e.ArchiveIssue)
	register(h, "UnarchiveIssue", e.UnarchiveIssue)
	register(h, "ListIssues", e.ListIssues)
	register(h, "BatchUpdateIssues", e.BatchUpdateIssues)
	register(h, "ListIssueEvents", e.ListIssueEvents)

	// Issue relations
	register(h, "CreateIssueRelation", e.CreateIssueRelation)
	registerNoOutput(h, "DeleteIssueRelation", e.DeleteIssueRelation)
	register(h, "ListIssueRelations", e.ListIssueRelations)

	// Comments
	register(h, "CreateComment", e.CreateComment)
	register(h, "UpdateComment", e.UpdateComment)
	registerNoOutput(h, "DeleteComment", e.DeleteComment)
	register(h, "ListComments", e.ListComments)

	// Projects and milestones
	register(h, "CreateProject", e.CreateProject)
	register(h, "GetProject", e.GetProject)
	register(h, "UpdateProject", e.UpdateProject)
	registerNoOutput(h, "DeleteProject", e.DeleteProject)
	register(h, "ListProjects", e.ListProjects)
	register(h, "CreateProjectMilestone", e.CreateProjectMilestone)
	register(h, "UpdateProjectMilestone", e.UpdateProjectMilestone)
	registerNoOutput(h, "DeleteProjectMilestone", e.DeleteProjectMilestone)
	register(h, "ListProjectMilestones", e.ListProjectMilestones)

	// Cycles
	register(h, "CreateCycle", e.CreateCycle)
	register(h, "GetCycle", e.GetCycle)
	register(h, "UpdateCycle", e.UpdateCycle)
	registerNoOutput(h, "DeleteCycle", e.DeleteCycle)
	register(h, "ListCycles", e.ListCycles)
	register(h, "CompleteCycle", e.CompleteCycle)

	// Webhooks
	register(h, "CreateWebhook", e.CreateWebhook)
	register(h, "GetWebhook", e.GetWebhook)
	register(h, "UpdateWebhook", e.UpdateWebhook)
	registerNoOutput(h, "DeleteWebhook", e.DeleteWebhook)
	register(h, "ListWebhooks", e.ListWebhooks)
	register(h, "ListWebhookDeliveries", e.ListWebhookDeliveries)
	register(h, "TestWebhook", e.TestWebhook)

	// Tags
	registerNoOutput(h, "TagResource", e.TagResource)
	registerNoOutput(h, "UntagResource", e.UntagResource)
	register(h, "ListTagsForResource", e.ListTagsForResource)
}
