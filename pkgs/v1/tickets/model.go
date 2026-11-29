package tickets

import (
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// Member roles.
const (
	RoleAdmin  = "ADMIN"
	RoleMember = "MEMBER"
	RoleGuest  = "GUEST"
)

// Workflow state types (Linear categories).
const (
	StateBacklog   = "BACKLOG"
	StateUnstarted = "UNSTARTED"
	StateStarted   = "STARTED"
	StateCompleted = "COMPLETED"
	StateCanceled  = "CANCELED"
)

// Issue priorities.
const (
	PriorityNone   = "NO_PRIORITY"
	PriorityUrgent = "URGENT"
	PriorityHigh   = "HIGH"
	PriorityMedium = "MEDIUM"
	PriorityLow    = "LOW"
)

// Project states.
const (
	ProjectPlanned   = "PLANNED"
	ProjectStarted   = "STARTED"
	ProjectPaused    = "PAUSED"
	ProjectCompleted = "COMPLETED"
	ProjectCanceled  = "CANCELED"
)

// Issue relation types. BLOCKED_BY and DUPLICATED_BY are only returned, as
// the inverse view of BLOCKS and DUPLICATE from the related issue's side.
const (
	RelationBlocks       = "BLOCKS"
	RelationBlockedBy    = "BLOCKED_BY"
	RelationDuplicate    = "DUPLICATE"
	RelationDuplicatedBy = "DUPLICATED_BY"
	RelationRelated      = "RELATED"
)

// Cycle statuses (computed).
const (
	CycleUpcoming  = "UPCOMING"
	CycleActive    = "ACTIVE"
	CycleCompleted = "COMPLETED"
)

// Webhook delivery statuses.
const (
	DeliveryPending   = "PENDING"
	DeliverySucceeded = "SUCCEEDED"
	DeliveryFailed    = "FAILED"
)

// Priorities lists every priority from most to least urgent (NO_PRIORITY last,
// which is how Linear sorts by priority).
var Priorities = []string{PriorityUrgent, PriorityHigh, PriorityMedium, PriorityLow, PriorityNone}

// StateTypes lists every workflow state type in board order.
var StateTypes = []string{StateBacklog, StateUnstarted, StateStarted, StateCompleted, StateCanceled}

// Workspace is the top-level tenant: it owns members, teams, labels,
// projects and webhooks.
type Workspace struct {
	WorkspaceId string           `json:"WorkspaceId"`
	Arn         string           `json:"Arn"`
	Name        string           `json:"Name"`
	UrlKey      string           `json:"UrlKey"`
	Description string           `json:"Description,omitempty"`
	CreatedAt   *types.Timestamp `json:"CreatedAt"`
	UpdatedAt   *types.Timestamp `json:"UpdatedAt"`
}

// Member is a person in a workspace. Principal links the member to an
// access key ID so API calls signed with that key act as the member.
type Member struct {
	MemberId    string           `json:"MemberId"`
	Arn         string           `json:"Arn"`
	WorkspaceId string           `json:"WorkspaceId"`
	Email       string           `json:"Email"`
	DisplayName string           `json:"DisplayName"`
	Role        string           `json:"Role"`
	Principal   string           `json:"Principal,omitempty"`
	Active      bool             `json:"Active"`
	CreatedAt   *types.Timestamp `json:"CreatedAt"`
	UpdatedAt   *types.Timestamp `json:"UpdatedAt"`
}

// Team groups issues under a key (ENG -> ENG-1, ENG-2, ...) with its own
// workflow states and cycles.
type Team struct {
	TeamId         string           `json:"TeamId"`
	Arn            string           `json:"Arn"`
	WorkspaceId    string           `json:"WorkspaceId"`
	Key            string           `json:"Key"`
	Name           string           `json:"Name"`
	Description    string           `json:"Description,omitempty"`
	Color          string           `json:"Color,omitempty"`
	IssueCount     int              `json:"IssueCount"`
	DefaultStateId string           `json:"DefaultStateId"`
	MemberIds      []string         `json:"MemberIds"`
	CreatedAt      *types.Timestamp `json:"CreatedAt"`
	UpdatedAt      *types.Timestamp `json:"UpdatedAt"`
}

// WorkflowState is a team-specific issue status of one of the StateTypes.
type WorkflowState struct {
	StateId     string  `json:"StateId"`
	TeamId      string  `json:"TeamId"`
	Name        string  `json:"Name"`
	Type        string  `json:"Type"`
	Color       string  `json:"Color"`
	Description string  `json:"Description,omitempty"`
	Position    float64 `json:"Position"`
}

// Label tags issues. Labels without TeamId are workspace-wide.
type Label struct {
	LabelId     string           `json:"LabelId"`
	Arn         string           `json:"Arn"`
	WorkspaceId string           `json:"WorkspaceId"`
	TeamId      string           `json:"TeamId,omitempty"`
	Name        string           `json:"Name"`
	Color       string           `json:"Color"`
	Description string           `json:"Description,omitempty"`
	CreatedAt   *types.Timestamp `json:"CreatedAt"`
}

// Issue is a ticket.
type Issue struct {
	IssueId     string           `json:"IssueId"`
	Arn         string           `json:"Arn"`
	Identifier  string           `json:"Identifier"`
	Number      int              `json:"Number"`
	WorkspaceId string           `json:"WorkspaceId"`
	TeamId      string           `json:"TeamId"`
	Title       string           `json:"Title"`
	Description string           `json:"Description,omitempty"`
	StateId     string           `json:"StateId"`
	StateType   string           `json:"StateType"`
	Priority    string           `json:"Priority"`
	Estimate    *int             `json:"Estimate,omitempty"`
	AssigneeId  string           `json:"AssigneeId,omitempty"`
	CreatorId   string           `json:"CreatorId,omitempty"`
	LabelIds    []string         `json:"LabelIds"`
	ProjectId   string           `json:"ProjectId,omitempty"`
	MilestoneId string           `json:"MilestoneId,omitempty"`
	CycleId     string           `json:"CycleId,omitempty"`
	ParentId    string           `json:"ParentId,omitempty"`
	DueDate     string           `json:"DueDate,omitempty"`
	SortOrder   float64          `json:"SortOrder"`
	CreatedAt   *types.Timestamp `json:"CreatedAt"`
	UpdatedAt   *types.Timestamp `json:"UpdatedAt"`
	StartedAt   *types.Timestamp `json:"StartedAt,omitempty"`
	CompletedAt *types.Timestamp `json:"CompletedAt,omitempty"`
	CanceledAt  *types.Timestamp `json:"CanceledAt,omitempty"`
	ArchivedAt  *types.Timestamp `json:"ArchivedAt,omitempty"`
}

// IssueRelation links two issues. Type is stored from IssueId's side.
type IssueRelation struct {
	RelationId     string           `json:"RelationId"`
	IssueId        string           `json:"IssueId"`
	RelatedIssueId string           `json:"RelatedIssueId"`
	Type           string           `json:"Type"`
	CreatorId      string           `json:"CreatorId,omitempty"`
	CreatedAt      *types.Timestamp `json:"CreatedAt"`
}

// Comment is a markdown comment on an issue, optionally replying to another.
type Comment struct {
	CommentId string           `json:"CommentId"`
	IssueId   string           `json:"IssueId"`
	AuthorId  string           `json:"AuthorId,omitempty"`
	Body      string           `json:"Body"`
	ParentId  string           `json:"ParentId,omitempty"`
	CreatedAt *types.Timestamp `json:"CreatedAt"`
	UpdatedAt *types.Timestamp `json:"UpdatedAt"`
	EditedAt  *types.Timestamp `json:"EditedAt,omitempty"`
}

// IssueEvent is one entry of an issue's activity history.
type IssueEvent struct {
	EventId   string           `json:"EventId"`
	IssueId   string           `json:"IssueId"`
	ActorId   string           `json:"ActorId,omitempty"`
	Type      string           `json:"Type"`
	Field     string           `json:"Field,omitempty"`
	FromValue string           `json:"FromValue,omitempty"`
	ToValue   string           `json:"ToValue,omitempty"`
	CreatedAt *types.Timestamp `json:"CreatedAt"`
}

// Issue event types.
const (
	EventCreated         = "CREATED"
	EventUpdated         = "UPDATED"
	EventArchived        = "ARCHIVED"
	EventUnarchived      = "UNARCHIVED"
	EventCommented       = "COMMENTED"
	EventRelationAdded   = "RELATION_ADDED"
	EventRelationRemoved = "RELATION_REMOVED"
)

// Project groups issues across teams toward a target date.
type Project struct {
	ProjectId   string           `json:"ProjectId"`
	Arn         string           `json:"Arn"`
	WorkspaceId string           `json:"WorkspaceId"`
	TeamIds     []string         `json:"TeamIds"`
	Name        string           `json:"Name"`
	Description string           `json:"Description,omitempty"`
	State       string           `json:"State"`
	LeadId      string           `json:"LeadId,omitempty"`
	MemberIds   []string         `json:"MemberIds"`
	Color       string           `json:"Color,omitempty"`
	StartDate   string           `json:"StartDate,omitempty"`
	TargetDate  string           `json:"TargetDate,omitempty"`
	CreatedAt   *types.Timestamp `json:"CreatedAt"`
	UpdatedAt   *types.Timestamp `json:"UpdatedAt"`
	CompletedAt *types.Timestamp `json:"CompletedAt,omitempty"`
	CanceledAt  *types.Timestamp `json:"CanceledAt,omitempty"`
	// Computed on read.
	Progress *Progress `json:"Progress,omitempty"`
}

// Progress summarizes the issues of a project or cycle. Canceled issues are
// excluded from Total; Percent is Completed/Total (0-100).
type Progress struct {
	Total     int     `json:"Total"`
	Started   int     `json:"Started"`
	Completed int     `json:"Completed"`
	Canceled  int     `json:"Canceled"`
	Percent   float64 `json:"Percent"`
	Scope     int     `json:"ScopeEstimate"`
	ScopeDone int     `json:"CompletedEstimate"`
}

// Milestone is a checkpoint inside a project.
type Milestone struct {
	MilestoneId string           `json:"MilestoneId"`
	ProjectId   string           `json:"ProjectId"`
	Name        string           `json:"Name"`
	Description string           `json:"Description,omitempty"`
	TargetDate  string           `json:"TargetDate,omitempty"`
	SortOrder   float64          `json:"SortOrder"`
	CreatedAt   *types.Timestamp `json:"CreatedAt"`
}

// Cycle is a team time-box (sprint).
type Cycle struct {
	CycleId     string           `json:"CycleId"`
	Arn         string           `json:"Arn"`
	WorkspaceId string           `json:"WorkspaceId"`
	TeamId      string           `json:"TeamId"`
	Number      int              `json:"Number"`
	Name        string           `json:"Name,omitempty"`
	Description string           `json:"Description,omitempty"`
	StartsAt    *types.Timestamp `json:"StartsAt"`
	EndsAt      *types.Timestamp `json:"EndsAt"`
	CompletedAt *types.Timestamp `json:"CompletedAt,omitempty"`
	CreatedAt   *types.Timestamp `json:"CreatedAt"`
	// Computed on read.
	Status   string    `json:"Status,omitempty"`
	Progress *Progress `json:"Progress,omitempty"`
}

// Webhook receives change events for a workspace. Secret signs deliveries
// and is never returned after creation.
type Webhook struct {
	WebhookId     string           `json:"WebhookId"`
	Arn           string           `json:"Arn"`
	WorkspaceId   string           `json:"WorkspaceId"`
	Url           string           `json:"Url"`
	Label         string           `json:"Label,omitempty"`
	Enabled       bool             `json:"Enabled"`
	ResourceTypes []string         `json:"ResourceTypes"`
	Secret        string           `json:"Secret,omitempty"`
	CreatedAt     *types.Timestamp `json:"CreatedAt"`
	UpdatedAt     *types.Timestamp `json:"UpdatedAt"`
}

// WebhookDelivery is one event delivery to one webhook.
type WebhookDelivery struct {
	DeliveryId     string           `json:"DeliveryId"`
	WebhookId      string           `json:"WebhookId"`
	EventId        string           `json:"EventId"`
	DetailType     string           `json:"DetailType"`
	Status         string           `json:"Status"`
	Attempts       int              `json:"Attempts"`
	LastStatusCode int              `json:"LastStatusCode,omitempty"`
	LastError      string           `json:"LastError,omitempty"`
	NextAttemptAt  *types.Timestamp `json:"NextAttemptAt,omitempty"`
	CreatedAt      *types.Timestamp `json:"CreatedAt"`
	UpdatedAt      *types.Timestamp `json:"UpdatedAt"`
	Payload        string           `json:"-"`
}

// Event resource types (webhook ResourceTypes filter values).
const (
	EventResourceWorkspace     = "Workspace"
	EventResourceMember        = "Member"
	EventResourceTeam          = "Team"
	EventResourceWorkflowState = "WorkflowState"
	EventResourceLabel         = "Label"
	EventResourceIssue         = "Issue"
	EventResourceIssueRelation = "IssueRelation"
	EventResourceComment       = "Comment"
	EventResourceProject       = "Project"
	EventResourceMilestone     = "ProjectMilestone"
	EventResourceCycle         = "Cycle"
)

// EventResourceTypes lists every resource type that emits events.
var EventResourceTypes = []string{
	EventResourceWorkspace, EventResourceMember, EventResourceTeam, EventResourceWorkflowState,
	EventResourceLabel, EventResourceIssue, EventResourceIssueRelation, EventResourceComment,
	EventResourceProject, EventResourceMilestone, EventResourceCycle,
}
