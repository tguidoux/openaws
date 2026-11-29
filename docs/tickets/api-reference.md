# OpenTickets API reference

Every action is a `POST /` with `X-Amz-Target: OpenTickets.<Action>` and an AWS JSON 1.1 body,
signed with SigV4 (signing name `tickets`). Input and output members are PascalCase. The Go types
in [`pkgs/v1/tickets`](../../pkgs/v1/tickets) (`<Action>Input` / `<Resource>Output`) are the
reference for every member.

Conventions shared by all actions:

- **IDs**: resources have prefixed IDs (`ws-…`, `team-…`, `iss-…`, `prj-…`). Issue inputs
  (`IssueId`, `ParentId`, `RelatedIssueId`) also accept the identifier (`ENG-123`, case-insensitive,
  including the identifiers an issue had before it moved team). Identifiers are unique per
  workspace: `ParentId` and `RelatedIssueId` resolve in the issue's workspace, and `GetIssue`,
  `UpdateIssue`, `ArchiveIssue`, `UnarchiveIssue`, `DeleteIssue` and `BatchUpdateIssues` accept a
  `WorkspaceId` for identifiers that exist in several workspaces (otherwise `ValidationException`).
  `GetWorkspace` accepts the URL key.
- **Updates**: members that are omitted are left unchanged; empty strings clear optional
  references (`"AssigneeId": ""` unassigns). Lists such as `LabelIds` replace the whole list.
- **Lists**: `MaxResults` (1-250, default 50) and `NextToken`. An invalid token is a `ValidationException`.
- **Idempotency**: `Create*` actions accept a `ClientToken` (max 64 characters). Repeating a request
  with the same token and input returns the original resource; the same token with different input
  is a `ConflictException`.
- **Responses**: actions without output return `{}`.

## Errors

| Code | HTTP | When |
|------|------|------|
| `ValidationException` | 400 | Missing or invalid member, invalid `NextToken`, reference to a resource of another team/workspace |
| `SerializationException` | 400 | The body is not valid JSON for the action |
| `UnknownOperationException` | 400 | Unknown action or missing `X-Amz-Target` |
| `AccessDeniedException` | 403 | The member linked to the access key lacks the role, or is deactivated |
| `ResourceNotFoundException` | 404 | The resource does not exist |
| `ConflictException` | 409 | Duplicate key/name/email, resource still in use, cyclic sub-issues, reused `ClientToken` |
| `ServiceQuotaExceededException` | 402 | A quota is reached (50 tags, 20 webhooks per workspace, 50 states per team) |
| `InternalServerException` | 500 | Unexpected server error |
| `MissingAuthenticationTokenException`, `InvalidSignatureException`, ... | 400 | SigV4 failures (shared auth middleware) |

## Permissions

Requests signed with an access key linked to a member (`Member.Principal`) act as that member:

| Role | Can |
|------|-----|
| `ADMIN` | Everything, including workspace settings, members, webhooks and deleting teams |
| `MEMBER` | Everything except workspace settings, members and webhooks |
| `GUEST` | Create, update and comment on issues; no configuration changes |

Access keys that are not linked to a member act as the account (full access), like the root user of
an AWS account. The acting member is recorded as `CreatorId`, `AuthorId` and `ActorId`.

## Workspaces

| Action | Input | Output |
|--------|-------|--------|
| `CreateWorkspace` | `Name`, `UrlKey`?, `Description`?, `Tags`?, `ClientToken`? | `Workspace` |
| `GetWorkspace` | `WorkspaceId` (ID or URL key) | `Workspace` |
| `UpdateWorkspace` | `WorkspaceId`, `Name`?, `UrlKey`?, `Description`? | `Workspace` |
| `DeleteWorkspace` | `WorkspaceId` — the workspace must have no teams, projects, labels or webhooks | — |
| `ListWorkspaces` | `MaxResults`?, `NextToken`? | `Workspaces`, `NextToken` |

## Members

| Action | Input | Output |
|--------|-------|--------|
| `CreateMember` | `WorkspaceId`, `Email`, `DisplayName`?, `Role`? (`ADMIN`, `MEMBER`, `GUEST`), `Principal`? (access key ID), `ClientToken`? | `Member` |
| `GetMember` | `MemberId` | `Member` |
| `UpdateMember` | `MemberId`, `Email`?, `DisplayName`?, `Role`?, `Principal`?, `Active`? | `Member` |
| `DeleteMember` | `MemberId` — assigned issues become unassigned | — |
| `ListMembers` | `WorkspaceId`, `TeamId`?, pagination | `Members`, `NextToken` |

## Teams

| Action | Input | Output |
|--------|-------|--------|
| `CreateTeam` | `WorkspaceId`, `Key` (1-7 chars, `[A-Z][A-Z0-9]*`), `Name`, `Description`?, `Color`?, `MemberIds`?, `Tags`?, `ClientToken`? | `Team` |
| `GetTeam` / `DeleteTeam` | `TeamId` — delete requires a team without issues | `Team` / — |
| `UpdateTeam` | `TeamId`, `Name`?, `Description`?, `Color`?, `DefaultStateId`? | `Team` |
| `ListTeams` | `WorkspaceId`, pagination | `Teams`, `NextToken` |
| `AddTeamMember` / `RemoveTeamMember` | `TeamId`, `MemberId` | `Team` |

New teams get the workflow states Backlog, Todo, In Progress, In Review, Done, Canceled and Duplicate;
new issues start in Todo (`DefaultStateId`).

## Workflow states

| Action | Input | Output |
|--------|-------|--------|
| `CreateWorkflowState` | `TeamId`, `Name`, `Type` (`BACKLOG`, `UNSTARTED`, `STARTED`, `COMPLETED`, `CANCELED`), `Color`?, `Description`?, `Position`? | `WorkflowState` |
| `UpdateWorkflowState` | `StateId`, `Name`?, `Color`?, `Description`?, `Position`? | `WorkflowState` |
| `DeleteWorkflowState` | `StateId` — not the default state, not used by issues, not the last `UNSTARTED`/`COMPLETED`/`CANCELED` state | — |
| `ListWorkflowStates` | `TeamId` | `WorkflowStates` (board order) |

## Labels

| Action | Input | Output |
|--------|-------|--------|
| `CreateLabel` | `WorkspaceId`, `Name`, `Color`?, `Description`?, `TeamId`? (team-only label) | `Label` |
| `UpdateLabel` | `LabelId`, `Name`?, `Color`?, `Description`? | `Label` |
| `DeleteLabel` | `LabelId` — removed from every issue | — |
| `ListLabels` | `WorkspaceId`, `TeamId`? (workspace + team labels), pagination | `Labels`, `NextToken` |

## Issues

| Action | Input | Output |
|--------|-------|--------|
| `CreateIssue` | `TeamId`, `Title`, `Description`?, `StateId`?, `Priority`?, `Estimate`?, `AssigneeId`?, `LabelIds`?, `ProjectId`?, `MilestoneId`?, `CycleId`?, `ParentId`?, `DueDate`? (`YYYY-MM-DD`), `SortOrder`?, `Tags`?, `ClientToken`? | `Issue` |
| `GetIssue` | `IssueId` (ID or identifier) | `Issue` |
| `UpdateIssue` | `IssueId` plus any of `TeamId`, `Title`, `Description`, `StateId`, `Priority`, `Estimate`, `ClearEstimate`, `AssigneeId`, `LabelIds`, `AddLabelIds`, `RemoveLabelIds`, `ProjectId`, `MilestoneId`, `CycleId`, `ParentId`, `DueDate`, `SortOrder` | `Issue` |
| `ArchiveIssue` / `UnarchiveIssue` | `IssueId` | `Issue` |
| `DeleteIssue` | `IssueId` — deletes comments, relations and history; sub-issues become top-level | — |
| `ListIssues` | `WorkspaceId`, `Filter`?, `Query`?, `IncludeArchived`?, `SortBy`?, `SortOrder`?, pagination | `Issues`, `NextToken` |
| `BatchUpdateIssues` | `IssueIds` (1-50), `Update` (an `UpdateIssue` input without `IssueId`) | `Successful`, `Failed` (`Id`, `Code`, `Message`) |
| `ListIssueEvents` | `IssueId`, pagination | `Events` (oldest first) |

- `Priority`: `URGENT`, `HIGH`, `MEDIUM`, `LOW`, `NO_PRIORITY` (default).
- `StateType`, `StartedAt`, `CompletedAt` and `CanceledAt` follow the state automatically.
- Moving an issue to another team (`TeamId`) gives it a new identifier; it keeps the same state
  type, drops its cycle and team-only labels, and the old identifier keeps resolving.
- A milestone implies its project, and the issue's team joins the project's teams.
- Sub-issues can nest 10 levels; making an issue a sub-issue of its own descendant is a `ConflictException`.
- `Filter` members (AND-ed; list values are OR-ed): `TeamIds`, `StateIds`, `StateTypes`,
  `AssigneeIds`, `Assigned` (bool), `CreatorIds`, `LabelIds`, `Priorities`, `ProjectId`,
  `MilestoneId`, `CycleId`, `ParentId`, `TopLevelOnly`, `DueBefore`, `DueAfter`.
- `Query` matches the title, description and identifier (case-insensitive).
- `SortBy`: `MANUAL` (default, `SortOrder` member), `PRIORITY`, `CREATED_AT`, `UPDATED_AT`,
  `DUE_DATE`, `TITLE`; `SortOrder`: `ASCENDING` (default) or `DESCENDING`.
- Issue events have a `Type` (`CREATED`, `UPDATED`, `ARCHIVED`, `UNARCHIVED`, `COMMENTED`,
  `RELATION_ADDED`, `RELATION_REMOVED`) and, for updates, the `Field` with `FromValue` and `ToValue`.

## Relations

| Action | Input | Output |
|--------|-------|--------|
| `CreateIssueRelation` | `IssueId`, `RelatedIssueId`, `Type` (`BLOCKS`, `BLOCKED_BY`, `DUPLICATE`, `DUPLICATED_BY`, `RELATED`) | `IssueRelation` |
| `DeleteIssueRelation` | `RelationId` | — |
| `ListIssueRelations` | `IssueId` | `Relations`, from the point of view of `IssueId` |

A pair of issues has at most one relation. `BLOCKED_BY` and `DUPLICATED_BY` are stored as the inverse type.

## Comments

| Action | Input | Output |
|--------|-------|--------|
| `CreateComment` | `IssueId`, `Body` (Markdown), `ParentId`? (reply; nested replies attach to the thread), `ClientToken`? | `Comment` |
| `UpdateComment` | `CommentId`, `Body` — author or admin only | `Comment` |
| `DeleteComment` | `CommentId` — deletes replies too; author or admin only | — |
| `ListComments` | `IssueId`, pagination | `Comments` (oldest first) |

## Projects and milestones

| Action | Input | Output |
|--------|-------|--------|
| `CreateProject` | `WorkspaceId`, `Name`, `Description`?, `State`? (`PLANNED`, `STARTED`, `PAUSED`, `COMPLETED`, `CANCELED`), `TeamIds`?, `LeadId`?, `MemberIds`?, `Color`?, `StartDate`?, `TargetDate`?, `Tags`?, `ClientToken`? | `Project` |
| `GetProject` / `DeleteProject` | `ProjectId` — delete keeps the issues (they leave the project) | `Project` / — |
| `UpdateProject` | `ProjectId` plus any create member | `Project` |
| `ListProjects` | `WorkspaceId`, `TeamId`?, `States`?, pagination | `Projects` (by target date), `NextToken` |
| `CreateProjectMilestone` | `ProjectId`, `Name`, `Description`?, `TargetDate`?, `SortOrder`? | `ProjectMilestone` |
| `UpdateProjectMilestone` | `MilestoneId`, `Name`?, `Description`?, `TargetDate`?, `SortOrder`? | `ProjectMilestone` |
| `DeleteProjectMilestone` | `MilestoneId` | — |
| `ListProjectMilestones` | `ProjectId` | `ProjectMilestones` |

Projects returned by `Get`, `Update` and `List` include `Progress`: `Total` and `Completed` issue
counts (canceled excluded), `Started`, `Canceled`, `Percent`, `ScopeEstimate` and `CompletedEstimate`.

## Cycles

| Action | Input | Output |
|--------|-------|--------|
| `CreateCycle` | `TeamId`, `StartsAt`, `EndsAt`, `Name`?, `Description`?, `Tags`?, `ClientToken`? | `Cycle` |
| `GetCycle` / `DeleteCycle` | `CycleId` — delete keeps the issues | `Cycle` / — |
| `UpdateCycle` | `CycleId`, `Name`?, `Description`?, `StartsAt`?, `EndsAt`? — not for completed cycles | `Cycle` |
| `CompleteCycle` | `CycleId`, `RolloverCycleId`? | `Cycle`, `RolledOverIssueIds` |
| `ListCycles` | `TeamId`, `Status`? (`UPCOMING`, `ACTIVE`, `COMPLETED`), pagination | `Cycles` (newest first), `NextToken` |

Cycles are numbered per team; uncompleted cycles of a team cannot overlap. `CompleteCycle` moves the
unfinished issues to `RolloverCycleId` (or out of any cycle). Cycles include a computed `Status` and `Progress`.

## Webhooks

| Action | Input | Output |
|--------|-------|--------|
| `CreateWebhook` | `WorkspaceId`, `Url`, `Label`?, `ResourceTypes`? (empty = all), `Enabled`?, `Secret`? (generated when omitted), `Tags`?, `ClientToken`? | `Webhook` (with `Secret`, only here) |
| `GetWebhook` / `DeleteWebhook` | `WebhookId` | `Webhook` / — |
| `UpdateWebhook` | `WebhookId`, `Url`?, `Label`?, `ResourceTypes`?, `Enabled`?, `Secret`? (rotation) | `Webhook` |
| `ListWebhooks` | `WorkspaceId`, pagination | `Webhooks`, `NextToken` |
| `ListWebhookDeliveries` | `WebhookId`, `Status`? (`PENDING`, `SUCCEEDED`, `FAILED`), pagination | `Deliveries` (newest first), `NextToken` |
| `TestWebhook` | `WebhookId` — queues a `Webhook Test` event | `DeliveryId` |

See [events.md](events.md) for the payload format and signature verification.

## Tags

| Action | Input | Output |
|--------|-------|--------|
| `TagResource` | `ResourceArn`, `Tags` (`[{"Key","Value"}]`) | — |
| `UntagResource` | `ResourceArn`, `TagKeys` | — |
| `ListTagsForResource` | `ResourceArn` | `Tags` |

Taggable resources: workspaces, teams, issues, projects, cycles and webhooks. `Create*` actions of
these resources accept `Tags` too.
