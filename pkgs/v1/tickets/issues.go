package tickets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// CreateIssueInput is the input of CreateIssue.
type CreateIssueInput struct {
	TeamId      string      `json:"TeamId"`
	Title       string      `json:"Title"`
	Description string      `json:"Description,omitempty"`
	StateId     string      `json:"StateId,omitempty"`
	Priority    string      `json:"Priority,omitempty"`
	Estimate    *int        `json:"Estimate,omitempty"`
	AssigneeId  string      `json:"AssigneeId,omitempty"`
	LabelIds    []string    `json:"LabelIds,omitempty"`
	ProjectId   string      `json:"ProjectId,omitempty"`
	MilestoneId string      `json:"MilestoneId,omitempty"`
	CycleId     string      `json:"CycleId,omitempty"`
	ParentId    string      `json:"ParentId,omitempty"`
	DueDate     string      `json:"DueDate,omitempty"`
	SortOrder   *float64    `json:"SortOrder,omitempty"`
	Tags        []types.Tag `json:"Tags,omitempty"`
	ClientToken string      `json:"ClientToken,omitempty"`
}

// IssueOutput wraps an issue.
type IssueOutput struct {
	Issue *Issue `json:"Issue"`
}

// GetIssueInput is the input of GetIssue, DeleteIssue, ArchiveIssue and
// UnarchiveIssue. IssueId accepts the ID or the identifier (ENG-123);
// identifiers are unique per workspace, so WorkspaceId disambiguates an
// identifier that exists in several workspaces.
type GetIssueInput struct {
	IssueId     string `json:"IssueId"`
	WorkspaceId string `json:"WorkspaceId,omitempty"`
}

// UpdateIssueInput is the input of UpdateIssue. Nil members are unchanged;
// empty strings clear optional members (assignee, project, cycle, ...).
// Changing TeamId moves the issue: it gets a new identifier (the old one
// keeps resolving), and team-specific members (state, cycle, team labels)
// are reset when they do not exist in the new team.
type UpdateIssueInput struct {
	IssueId string `json:"IssueId"`
	// WorkspaceId scopes an identifier given as IssueId (optional).
	WorkspaceId    string    `json:"WorkspaceId,omitempty"`
	TeamId         *string   `json:"TeamId,omitempty"`
	Title          *string   `json:"Title,omitempty"`
	Description    *string   `json:"Description,omitempty"`
	StateId        *string   `json:"StateId,omitempty"`
	Priority       *string   `json:"Priority,omitempty"`
	Estimate       *int      `json:"Estimate,omitempty"`
	ClearEstimate  bool      `json:"ClearEstimate,omitempty"`
	AssigneeId     *string   `json:"AssigneeId,omitempty"`
	LabelIds       *[]string `json:"LabelIds,omitempty"`
	AddLabelIds    []string  `json:"AddLabelIds,omitempty"`
	RemoveLabelIds []string  `json:"RemoveLabelIds,omitempty"`
	ProjectId      *string   `json:"ProjectId,omitempty"`
	MilestoneId    *string   `json:"MilestoneId,omitempty"`
	CycleId        *string   `json:"CycleId,omitempty"`
	ParentId       *string   `json:"ParentId,omitempty"`
	DueDate        *string   `json:"DueDate,omitempty"`
	SortOrder      *float64  `json:"SortOrder,omitempty"`
}

// IssueFilter narrows ListIssues. Members are AND-ed; values inside a list
// member are OR-ed.
type IssueFilter struct {
	TeamIds     []string `json:"TeamIds,omitempty"`
	StateIds    []string `json:"StateIds,omitempty"`
	StateTypes  []string `json:"StateTypes,omitempty"`
	AssigneeIds []string `json:"AssigneeIds,omitempty"`
	// Assigned true keeps assigned issues only, false unassigned only.
	Assigned    *bool    `json:"Assigned,omitempty"`
	CreatorIds  []string `json:"CreatorIds,omitempty"`
	LabelIds    []string `json:"LabelIds,omitempty"`
	Priorities  []string `json:"Priorities,omitempty"`
	ProjectId   string   `json:"ProjectId,omitempty"`
	MilestoneId string   `json:"MilestoneId,omitempty"`
	CycleId     string   `json:"CycleId,omitempty"`
	ParentId    string   `json:"ParentId,omitempty"`
	// TopLevelOnly excludes sub-issues.
	TopLevelOnly bool   `json:"TopLevelOnly,omitempty"`
	DueBefore    string `json:"DueBefore,omitempty"`
	DueAfter     string `json:"DueAfter,omitempty"`
}

// Sort keys of ListIssues.
const (
	SortManual    = "MANUAL"
	SortPriority  = "PRIORITY"
	SortCreatedAt = "CREATED_AT"
	SortUpdatedAt = "UPDATED_AT"
	SortDueDate   = "DUE_DATE"
	SortTitle     = "TITLE"
)

var sortKeys = []string{SortManual, SortPriority, SortCreatedAt, SortUpdatedAt, SortDueDate, SortTitle}

// ListIssuesInput is the input of ListIssues. WorkspaceId is required.
type ListIssuesInput struct {
	WorkspaceId     string       `json:"WorkspaceId"`
	Filter          *IssueFilter `json:"Filter,omitempty"`
	Query           string       `json:"Query,omitempty"`
	IncludeArchived bool         `json:"IncludeArchived,omitempty"`
	// SortBy is MANUAL (default), PRIORITY, CREATED_AT, UPDATED_AT, DUE_DATE or TITLE.
	SortBy string `json:"SortBy,omitempty"`
	// SortOrder is ASCENDING (default) or DESCENDING.
	SortOrder string `json:"SortOrder,omitempty"`
	ListInput
}

// ListIssuesOutput is the output of ListIssues.
type ListIssuesOutput struct {
	Issues    []*Issue `json:"Issues"`
	NextToken string   `json:"NextToken,omitempty"`
}

// BatchUpdateIssuesInput applies the same update to several issues.
// WorkspaceId (optional) scopes identifiers given in IssueIds.
type BatchUpdateIssuesInput struct {
	IssueIds    []string         `json:"IssueIds"`
	WorkspaceId string           `json:"WorkspaceId,omitempty"`
	Update      UpdateIssueInput `json:"Update"`
}

// BatchError reports one failed entry of a batch action.
type BatchError struct {
	Id      string `json:"Id"`
	Code    string `json:"Code"`
	Message string `json:"Message"`
}

// BatchUpdateIssuesOutput is the output of BatchUpdateIssues (AWS batch
// shape: per-entry success and failure, HTTP 200 overall).
type BatchUpdateIssuesOutput struct {
	Successful []*Issue     `json:"Successful"`
	Failed     []BatchError `json:"Failed"`
}

// ListIssueEventsInput is the input of ListIssueEvents.
type ListIssueEventsInput struct {
	IssueId string `json:"IssueId"`
	ListInput
}

// ListIssueEventsOutput is the output of ListIssueEvents (oldest first).
type ListIssueEventsOutput struct {
	Events    []*IssueEvent `json:"Events"`
	NextToken string        `json:"NextToken,omitempty"`
}

// issueRecord is the stored form of an issue (with the previous identifiers
// it had in other teams, which keep resolving).
type issueRecord struct {
	Issue
	PreviousIdentifiers []string `json:"PreviousIdentifiers,omitempty"`
}

// resolveIssue loads an issue by ID or by identifier (ENG-123,
// case-insensitive) in any workspace.
func resolveIssue(r kv.Reader, ref string) (*issueRecord, error) {
	return resolveIssueIn(r, "", ref)
}

// resolveIssueIn loads an issue by ID or identifier. Identifiers are unique
// per workspace: with wsID they resolve in that workspace; without, they
// must match a single issue across workspaces.
func resolveIssueIn(r kv.Reader, wsID, ref string) (*issueRecord, error) {
	if ref == "" {
		return nil, types.NewValidationError("IssueId is required")
	}
	rec := new(issueRecord)
	err := kv.GetJSON(r, bIssues, ref, rec)
	if err == nil {
		return rec, nil
	}
	if !errors.Is(err, kv.ErrNotFound) {
		return nil, err
	}
	ident := strings.ToUpper(ref)
	var id string
	if wsID != "" {
		id, _ = uniqGet(r, uniqIdentifier, wsID, ident)
	} else {
		ids, err := idxList(r, idxIdentifiers, ident)
		if err != nil {
			return nil, err
		}
		if len(ids) > 1 {
			return nil, types.NewValidationError("Identifier %s exists in several workspaces; pass the IssueId or the WorkspaceId", ident)
		}
		if len(ids) == 1 {
			id = ids[0]
		}
	}
	if id != "" {
		if err := kv.GetJSON(r, bIssues, id, rec); err == nil {
			return rec, nil
		}
	}
	return nil, types.NewNotFound("Issue", ref)
}

// claimIdentifier reserves an identifier in the issue's workspace.
func claimIdentifier(w *txn, is *Issue) error {
	if err := uniqClaim(w, uniqIdentifier, is.WorkspaceId, is.Identifier, is.IssueId, "Identifier"); err != nil {
		return err
	}
	return idxPut(w, idxIdentifiers, is.Identifier, is.IssueId)
}

func releaseIdentifier(w *txn, wsID, ident, issueID string) error {
	if err := uniqRelease(w, uniqIdentifier, wsID, ident); err != nil {
		return err
	}
	return idxDelete(w, idxIdentifiers, ident, issueID)
}

// issueIndexes lists every (index, scope) pair an issue is indexed under.
func issueIndexes(is *Issue) [][2]string {
	out := [][2]string{
		{idxWsIssues, is.WorkspaceId}, {idxTeamIssues, is.TeamId}, {idxStateIssues, is.StateId},
	}
	for _, l := range is.LabelIds {
		out = append(out, [2]string{idxLabelIssues, l})
	}
	for _, p := range [][2]string{
		{idxProjectIssues, is.ProjectId}, {idxMilestoneIssues, is.MilestoneId}, {idxCycleIssues, is.CycleId},
		{idxAssigneeIssues, is.AssigneeId}, {idxChildIssues, is.ParentId},
	} {
		if p[1] != "" {
			out = append(out, p)
		}
	}
	return out
}

func putIssue(w *txn, old *Issue, rec *issueRecord) error {
	if old != nil {
		for _, p := range issueIndexes(old) {
			if err := idxDelete(w, p[0], p[1], old.IssueId); err != nil {
				return err
			}
		}
	}
	for _, p := range issueIndexes(&rec.Issue) {
		if err := idxPut(w, p[0], p[1], rec.IssueId); err != nil {
			return err
		}
	}
	return kv.PutJSON(w, bIssues, rec.IssueId, rec)
}

// recordEvent appends an entry to an issue's activity history.
func (w *txn) recordEvent(issueID, actorID, typ, field, from, to string) error {
	seq, err := w.nextSeq("activity")
	if err != nil {
		return err
	}
	ev := &IssueEvent{
		EventId: newID("iev"), IssueId: issueID, ActorId: actorID, Type: typ, Field: field,
		FromValue: from, ToValue: to, CreatedAt: types.NewTimestamp(types.Now()),
	}
	return kv.PutJSON(w, bActivity, fmt.Sprintf("%s/%016d", issueID, seq), ev)
}

// nextSeq increments and returns a global counter.
func (w *txn) nextSeq(name string) (int64, error) {
	var n int64
	raw, err := w.Get(bCounters, name)
	switch {
	case err == nil:
		n, _ = strconv.ParseInt(string(raw), 10, 64)
	case !errors.Is(err, kv.ErrNotFound):
		return 0, err
	}
	n++
	return n, w.Put(bCounters, name, []byte(strconv.FormatInt(n, 10)))
}

// CreateIssue creates an issue in a team. The identifier is allocated from
// the team's counter (ENG-1, ENG-2, ...) in the same transaction.
func (e *Engine) CreateIssue(ctx context.Context, in *CreateIssueInput) (*IssueOutput, error) {
	if err := validateRequired("title", in.Title, MaxTitleLength); err != nil {
		return nil, err
	}
	if err := validateLength("description", in.Description, MaxDescriptionLength); err != nil {
		return nil, err
	}
	if in.Priority == "" {
		in.Priority = PriorityNone
	}
	if err := validateEnum("priority", in.Priority, Priorities); err != nil {
		return nil, err
	}
	if err := validateEstimate(in.Estimate); err != nil {
		return nil, err
	}
	if err := validateDate("DueDate", in.DueDate); err != nil {
		return nil, err
	}
	if err := ValidateTags(in.Tags); err != nil {
		return nil, err
	}
	var out *Issue
	err := e.update(func(w *txn) error {
		t, err := getTeam(w, in.TeamId)
		if err != nil {
			return err
		}
		existing, commit, err := idempotent(w, "CreateIssue", in.ClientToken, in)
		if err != nil {
			return err
		}
		if existing != "" {
			rec, err := resolveIssue(w, existing)
			if err != nil {
				return err
			}
			out = &rec.Issue
			return nil
		}
		act, err := actorID(ctx, w, t.WorkspaceId)
		if err != nil {
			return err
		}
		now := types.Now()
		t.IssueCount++
		is := Issue{
			IssueId: newID("iss"), Number: t.IssueCount, WorkspaceId: t.WorkspaceId, TeamId: t.TeamId,
			Title: in.Title, Description: in.Description, Priority: in.Priority, Estimate: in.Estimate,
			CreatorId: act, DueDate: in.DueDate, LabelIds: []string{},
			SortOrder: float64(now.UnixMilli()), CreatedAt: types.NewTimestamp(now), UpdatedAt: types.NewTimestamp(now),
		}
		is.Identifier = fmt.Sprintf("%s-%d", t.Key, is.Number)
		is.Arn = e.account.ARN(types.ResourceIssue, is.IssueId)
		if in.SortOrder != nil {
			is.SortOrder = *in.SortOrder
		}
		stateID := in.StateId
		if stateID == "" {
			stateID = t.DefaultStateId
		}
		if err := w.setIssueState(&is, stateID); err != nil {
			return err
		}
		if err := w.setIssueRefs(&is, t, in.AssigneeId, in.LabelIds, in.ProjectId, in.MilestoneId, in.CycleId, in.ParentId); err != nil {
			return err
		}
		if err := claimIdentifier(w, &is); err != nil {
			return err
		}
		if err := kv.PutJSON(w, bTeams, t.TeamId, t); err != nil {
			return err
		}
		rec := &issueRecord{Issue: is}
		if err := putIssue(w, nil, rec); err != nil {
			return err
		}
		if err := setTagsTx(w, is.Arn, in.Tags); err != nil {
			return err
		}
		if err := w.recordEvent(is.IssueId, act, EventCreated, "", "", ""); err != nil {
			return err
		}
		if err := w.emit(is.WorkspaceId, EventResourceIssue, "Created", is.Arn, act, is, nil); err != nil {
			return err
		}
		out = &rec.Issue
		return commit(is.IssueId)
	})
	if err != nil {
		return nil, err
	}
	return &IssueOutput{Issue: out}, nil
}

// setIssueState moves the issue to stateID (which must belong to its team)
// and maintains StartedAt / CompletedAt / CanceledAt.
func (w *txn) setIssueState(is *Issue, stateID string) error {
	s, err := getState(w, stateID)
	if err != nil {
		return err
	}
	if s.TeamId != is.TeamId {
		return types.NewValidationError("Workflow state %s does not belong to the issue's team", stateID)
	}
	ts := types.NewTimestamp(types.Now())
	is.StateId, is.StateType = s.StateId, s.Type
	switch s.Type {
	case StateBacklog, StateUnstarted:
		is.StartedAt, is.CompletedAt, is.CanceledAt = nil, nil, nil
	case StateStarted:
		if is.StartedAt == nil {
			is.StartedAt = ts
		}
		is.CompletedAt, is.CanceledAt = nil, nil
	case StateCompleted:
		if is.CompletedAt == nil {
			is.CompletedAt = ts
		}
		is.CanceledAt = nil
	case StateCanceled:
		if is.CanceledAt == nil {
			is.CanceledAt = ts
		}
		is.CompletedAt = nil
	}
	return nil
}

// setIssueRefs validates and sets the references of a new issue.
func (w *txn) setIssueRefs(is *Issue, t *Team, assignee string, labels []string, project, milestone, cycle, parent string) error {
	if err := w.checkAssignee(is.WorkspaceId, assignee); err != nil {
		return err
	}
	is.AssigneeId = assignee
	labels = dedupe(labels)
	if err := w.checkLabels(is, labels); err != nil {
		return err
	}
	is.LabelIds = labels
	if err := w.checkProject(is, t, project, milestone); err != nil {
		return err
	}
	if err := w.checkCycle(is, cycle); err != nil {
		return err
	}
	return w.checkParent(is, parent)
}

func (w *txn) checkAssignee(wsID, assignee string) error {
	if assignee == "" {
		return nil
	}
	return requireMember(w, wsID, assignee, "AssigneeId")
}

func (w *txn) checkLabels(is *Issue, labels []string) error {
	if len(labels) > MaxLabelsPerIssue {
		return types.NewValidationError("An issue can have at most %d labels", MaxLabelsPerIssue)
	}
	for _, id := range labels {
		l, err := getLabel(w, id)
		if err != nil {
			return types.NewValidationError("Label %s does not exist", id)
		}
		if l.WorkspaceId != is.WorkspaceId || (l.TeamId != "" && l.TeamId != is.TeamId) {
			return types.NewValidationError("Label %s is not available to team %s", id, is.TeamId)
		}
	}
	return nil
}

// checkProject sets ProjectId/MilestoneId. A milestone implies its project;
// the issue's team is added to the project's teams.
func (w *txn) checkProject(is *Issue, t *Team, project, milestone string) error {
	if milestone != "" {
		m, err := getMilestone(w, milestone)
		if err != nil {
			return types.NewValidationError("Project milestone %s does not exist", milestone)
		}
		if project != "" && project != m.ProjectId {
			return types.NewValidationError("Project milestone %s does not belong to project %s", milestone, project)
		}
		project = m.ProjectId
	}
	is.ProjectId, is.MilestoneId = project, milestone
	if project == "" {
		return nil
	}
	p, err := getProject(w, project)
	if err != nil {
		return types.NewValidationError("Project %s does not exist", project)
	}
	if p.WorkspaceId != is.WorkspaceId {
		return types.NewValidationError("Project %s does not belong to workspace %s", project, is.WorkspaceId)
	}
	if indexOf(p.TeamIds, t.TeamId) < 0 {
		p.TeamIds = append(p.TeamIds, t.TeamId)
		return kv.PutJSON(w, bProjects, p.ProjectId, p)
	}
	return nil
}

func (w *txn) checkCycle(is *Issue, cycle string) error {
	is.CycleId = cycle
	if cycle == "" {
		return nil
	}
	c, err := getCycle(w, cycle)
	if err != nil {
		return types.NewValidationError("Cycle %s does not exist", cycle)
	}
	if c.TeamId != is.TeamId {
		return types.NewValidationError("Cycle %s does not belong to the issue's team", cycle)
	}
	if c.CompletedAt != nil {
		return types.NewValidationError("Cycle %s is completed", cycle)
	}
	return nil
}

// checkParent sets ParentId, rejecting cycles in the sub-issue tree and
// trees deeper than MaxSubIssueDepth.
func (w *txn) checkParent(is *Issue, parent string) error {
	is.ParentId = ""
	if parent == "" {
		return nil
	}
	p, err := resolveIssueIn(w, is.WorkspaceId, parent)
	if err != nil {
		return types.NewValidationError("Parent issue %s does not exist", parent)
	}
	if p.WorkspaceId != is.WorkspaceId {
		return types.NewValidationError("Parent issue %s belongs to another workspace", parent)
	}
	depth := 1
	for cur := p; cur != nil; depth++ {
		if cur.IssueId == is.IssueId {
			return types.NewConflict("Issue %s cannot be a sub-issue of its own sub-issue %s", is.Identifier, p.Identifier)
		}
		if depth > MaxSubIssueDepth {
			return types.NewValidationError("Sub-issues can be nested at most %d levels deep", MaxSubIssueDepth)
		}
		if cur.ParentId == "" {
			break
		}
		cur, err = resolveIssue(w, cur.ParentId)
		if err != nil {
			break
		}
	}
	is.ParentId = p.IssueId
	return nil
}

// GetIssue returns an issue by ID or identifier.
func (e *Engine) GetIssue(ctx context.Context, in *GetIssueInput) (*IssueOutput, error) {
	var out *Issue
	err := e.view(func(r kv.Reader) error {
		rec, err := resolveIssueIn(r, in.WorkspaceId, in.IssueId)
		if err != nil {
			return err
		}
		out = &rec.Issue
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &IssueOutput{Issue: out}, nil
}

// UpdateIssue changes an issue.
func (e *Engine) UpdateIssue(ctx context.Context, in *UpdateIssueInput) (*IssueOutput, error) {
	var out *Issue
	err := e.update(func(w *txn) error {
		rec, err := resolveIssueIn(w, in.WorkspaceId, in.IssueId)
		if err != nil {
			return err
		}
		act, err := actorID(ctx, w, rec.WorkspaceId)
		if err != nil {
			return err
		}
		out, err = w.applyIssueUpdateRec(ctx, rec, in, act)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &IssueOutput{Issue: out}, nil
}

// applyIssueUpdate applies in to an issue inside an existing transaction.
func (w *txn) applyIssueUpdate(ctx context.Context, is *Issue, in *UpdateIssueInput, act string) (*Issue, error) {
	rec, err := resolveIssue(w, is.IssueId)
	if err != nil {
		return nil, err
	}
	return w.applyIssueUpdateRec(ctx, rec, in, act)
}

func (w *txn) applyIssueUpdateRec(ctx context.Context, rec *issueRecord, in *UpdateIssueInput, act string) (*Issue, error) {
	old := rec.Issue
	old.LabelIds = append([]string{}, rec.LabelIds...)
	is := &rec.Issue
	now := types.Now()
	type change struct{ field, from, to string }
	var changes []change
	note := func(field, from, to string) {
		if from != to {
			changes = append(changes, change{field, from, to})
		}
	}

	team, err := getTeam(w, is.TeamId)
	if err != nil {
		return nil, err
	}
	if in.TeamId != nil && *in.TeamId != is.TeamId {
		nt, err := getTeam(w, *in.TeamId)
		if err != nil {
			return nil, err
		}
		if nt.WorkspaceId != is.WorkspaceId {
			return nil, types.NewValidationError("Team %s belongs to another workspace", nt.TeamId)
		}
		if err := w.moveIssueTeam(rec, team, nt, in); err != nil {
			return nil, err
		}
		note("TeamId", old.TeamId, nt.TeamId)
		note("Identifier", old.Identifier, is.Identifier)
		team = nt
	}
	if in.Title != nil {
		if err := validateRequired("title", *in.Title, MaxTitleLength); err != nil {
			return nil, err
		}
		is.Title = *in.Title
		note("Title", old.Title, is.Title)
	}
	if in.Description != nil {
		if err := validateLength("description", *in.Description, MaxDescriptionLength); err != nil {
			return nil, err
		}
		is.Description = *in.Description
		if old.Description != is.Description {
			changes = append(changes, change{"Description", "", ""})
		}
	}
	if in.StateId != nil && *in.StateId != is.StateId {
		if err := w.setIssueState(is, *in.StateId); err != nil {
			return nil, err
		}
		note("StateId", old.StateId, is.StateId)
	}
	if in.Priority != nil {
		if err := validateEnum("priority", *in.Priority, Priorities); err != nil {
			return nil, err
		}
		is.Priority = *in.Priority
		note("Priority", old.Priority, is.Priority)
	}
	if in.ClearEstimate {
		is.Estimate = nil
	} else if in.Estimate != nil {
		if err := validateEstimate(in.Estimate); err != nil {
			return nil, err
		}
		v := *in.Estimate
		is.Estimate = &v
	}
	note("Estimate", intStr(old.Estimate), intStr(is.Estimate))
	if in.AssigneeId != nil && *in.AssigneeId != is.AssigneeId {
		if err := w.checkAssignee(is.WorkspaceId, *in.AssigneeId); err != nil {
			return nil, err
		}
		is.AssigneeId = *in.AssigneeId
		note("AssigneeId", old.AssigneeId, is.AssigneeId)
	}
	if in.LabelIds != nil || len(in.AddLabelIds) > 0 || len(in.RemoveLabelIds) > 0 {
		labels := is.LabelIds
		if in.LabelIds != nil {
			labels = *in.LabelIds
		}
		labels = append(append([]string{}, labels...), in.AddLabelIds...)
		labels = slices.DeleteFunc(dedupe(labels), func(l string) bool { return slices.Contains(in.RemoveLabelIds, l) })
		if err := w.checkLabels(is, labels); err != nil {
			return nil, err
		}
		is.LabelIds = labels
		note("LabelIds", strings.Join(old.LabelIds, ","), strings.Join(is.LabelIds, ","))
	}
	if in.ProjectId != nil || in.MilestoneId != nil {
		project, milestone := strOr(in.ProjectId, is.ProjectId), strOr(in.MilestoneId, is.MilestoneId)
		if in.ProjectId != nil && *in.ProjectId != old.ProjectId && in.MilestoneId == nil {
			milestone = ""
		}
		if err := w.checkProject(is, team, project, milestone); err != nil {
			return nil, err
		}
		note("ProjectId", old.ProjectId, is.ProjectId)
		note("MilestoneId", old.MilestoneId, is.MilestoneId)
	}
	if in.CycleId != nil && *in.CycleId != is.CycleId {
		if err := w.checkCycle(is, *in.CycleId); err != nil {
			return nil, err
		}
		note("CycleId", old.CycleId, is.CycleId)
	}
	if in.ParentId != nil && *in.ParentId != is.ParentId {
		if err := w.checkParent(is, *in.ParentId); err != nil {
			return nil, err
		}
		note("ParentId", old.ParentId, is.ParentId)
	}
	if in.DueDate != nil {
		if err := validateDate("DueDate", *in.DueDate); err != nil {
			return nil, err
		}
		is.DueDate = *in.DueDate
		note("DueDate", old.DueDate, is.DueDate)
	}
	if in.SortOrder != nil {
		is.SortOrder = *in.SortOrder
	}
	if len(changes) == 0 && is.SortOrder == old.SortOrder {
		return is, nil
	}
	is.UpdatedAt = types.NewTimestamp(now)
	if err := putIssue(w, &old, rec); err != nil {
		return nil, err
	}
	diff := map[string]any{}
	for _, c := range changes {
		if err := w.recordEvent(is.IssueId, act, EventUpdated, c.field, c.from, c.to); err != nil {
			return nil, err
		}
		diff[c.field] = c.from
	}
	if _, ok := diff["Description"]; ok {
		diff["Description"] = old.Description
	}
	if err := w.emit(is.WorkspaceId, EventResourceIssue, "Updated", is.Arn, act, is, diff); err != nil {
		return nil, err
	}
	return is, nil
}

// moveIssueTeam moves rec to team nt with a new identifier.
func (w *txn) moveIssueTeam(rec *issueRecord, from, nt *Team, in *UpdateIssueInput) error {
	is := &rec.Issue
	nt.IssueCount++
	rec.PreviousIdentifiers = append(rec.PreviousIdentifiers, is.Identifier)
	is.TeamId, is.Number = nt.TeamId, nt.IssueCount
	is.Identifier = fmt.Sprintf("%s-%d", nt.Key, nt.IssueCount)
	if err := claimIdentifier(w, is); err != nil {
		return err
	}
	if err := kv.PutJSON(w, bTeams, nt.TeamId, nt); err != nil {
		return err
	}
	// Keep the same state type when the caller does not pick a state.
	if in.StateId == nil || *in.StateId == is.StateId {
		states, err := teamStates(w, nt.TeamId)
		if err != nil {
			return err
		}
		target := nt.DefaultStateId
		for _, s := range states {
			if s.Type == is.StateType {
				target = s.StateId
				break
			}
		}
		if err := w.setIssueState(is, target); err != nil {
			return err
		}
	}
	if is.CycleId != "" && (in.CycleId == nil || *in.CycleId == is.CycleId) {
		is.CycleId = ""
	}
	is.LabelIds = slices.DeleteFunc(is.LabelIds, func(id string) bool {
		l, err := getLabel(w, id)
		return err != nil || (l.TeamId != "" && l.TeamId != nt.TeamId)
	})
	return nil
}

// ArchiveIssue hides an issue from ListIssues (unless IncludeArchived).
func (e *Engine) ArchiveIssue(ctx context.Context, in *GetIssueInput) (*IssueOutput, error) {
	return e.setArchived(ctx, in, true)
}

// UnarchiveIssue restores an archived issue.
func (e *Engine) UnarchiveIssue(ctx context.Context, in *GetIssueInput) (*IssueOutput, error) {
	return e.setArchived(ctx, in, false)
}

func (e *Engine) setArchived(ctx context.Context, in *GetIssueInput, archive bool) (*IssueOutput, error) {
	var out *Issue
	err := e.update(func(w *txn) error {
		rec, err := resolveIssueIn(w, in.WorkspaceId, in.IssueId)
		if err != nil {
			return err
		}
		out = &rec.Issue
		if (rec.ArchivedAt != nil) == archive {
			return nil
		}
		act, err := actorID(ctx, w, rec.WorkspaceId)
		if err != nil {
			return err
		}
		now := types.NewTimestamp(types.Now())
		typ, action := EventUnarchived, "Unarchived"
		rec.ArchivedAt = nil
		if archive {
			rec.ArchivedAt, typ, action = now, EventArchived, "Archived"
		}
		rec.UpdatedAt = now
		if err := kv.PutJSON(w, bIssues, rec.IssueId, rec); err != nil {
			return err
		}
		if err := w.recordEvent(rec.IssueId, act, typ, "", "", ""); err != nil {
			return err
		}
		return w.emit(rec.WorkspaceId, EventResourceIssue, action, rec.Arn, act, rec.Issue, nil)
	})
	if err != nil {
		return nil, err
	}
	return &IssueOutput{Issue: out}, nil
}

// DeleteIssue permanently deletes an issue with its comments, relations,
// activity and tags. Sub-issues are detached (they become top-level).
func (e *Engine) DeleteIssue(ctx context.Context, in *GetIssueInput) error {
	return e.update(func(w *txn) error {
		rec, err := resolveIssueIn(w, in.WorkspaceId, in.IssueId)
		if err != nil {
			return err
		}
		act, err := actorID(ctx, w, rec.WorkspaceId)
		if err != nil {
			return err
		}
		children, err := idxList(w, idxChildIssues, rec.IssueId)
		if err != nil {
			return err
		}
		empty := ""
		for _, id := range children {
			child, err := getIssueByID(w, id)
			if err != nil {
				continue
			}
			if _, err := w.applyIssueUpdate(ctx, child, &UpdateIssueInput{ParentId: &empty}, act); err != nil {
				return err
			}
		}
		rels, err := loadAll[IssueRelation](w, bRelations, idxIssueRelations, rec.IssueId, "IssueRelation")
		if err != nil {
			return err
		}
		for _, rel := range rels {
			if err := deleteRelationTx(w, rel); err != nil {
				return err
			}
		}
		comments, err := idxList(w, idxIssueComments, rec.IssueId)
		if err != nil {
			return err
		}
		for _, id := range comments {
			if err := w.Delete(bComments, id); err != nil {
				return err
			}
			if err := idxDelete(w, idxIssueComments, rec.IssueId, id); err != nil {
				return err
			}
		}
		events, err := w.List(bActivity, rec.IssueId+"/")
		if err != nil {
			return err
		}
		for _, ev := range events {
			if err := w.Delete(bActivity, ev.Key); err != nil {
				return err
			}
		}
		for _, p := range issueIndexes(&rec.Issue) {
			if err := idxDelete(w, p[0], p[1], rec.IssueId); err != nil {
				return err
			}
		}
		for _, ident := range append(rec.PreviousIdentifiers, rec.Identifier) {
			if err := releaseIdentifier(w, rec.WorkspaceId, ident, rec.IssueId); err != nil {
				return err
			}
		}
		if err := deleteTagsTx(w, rec.Arn); err != nil {
			return err
		}
		if err := w.emit(rec.WorkspaceId, EventResourceIssue, "Deleted", rec.Arn, act, rec.Issue, nil); err != nil {
			return err
		}
		return w.Delete(bIssues, rec.IssueId)
	})
}

// ListIssues lists the issues of a workspace matching Filter and Query.
func (e *Engine) ListIssues(ctx context.Context, in *ListIssuesInput) (*ListIssuesOutput, error) {
	f := in.Filter
	if f == nil {
		f = &IssueFilter{}
	}
	if in.SortBy == "" {
		in.SortBy = SortManual
	}
	if err := validateEnum("sortBy", in.SortBy, sortKeys); err != nil {
		return nil, err
	}
	if in.SortOrder == "" {
		in.SortOrder = "ASCENDING"
	}
	if err := validateEnum("sortOrder", in.SortOrder, []string{"ASCENDING", "DESCENDING"}); err != nil {
		return nil, err
	}
	for _, p := range f.Priorities {
		if err := validateEnum("filter.priorities", p, Priorities); err != nil {
			return nil, err
		}
	}
	for _, s := range f.StateTypes {
		if err := validateEnum("filter.stateTypes", s, StateTypes); err != nil {
			return nil, err
		}
	}
	offset, err := types.DecodeNextToken(in.NextToken)
	if err != nil {
		return nil, err
	}
	limit := in.MaxResults
	if limit == 0 {
		limit = types.DefaultMaxResults
	}
	// Issues are sorted before paging, so every candidate must be seen; only
	// the compact header of each is decoded, and the full record of the
	// issues in the page is loaded afterwards.
	var headers []*issueHeader
	err = e.view(func(r kv.Reader) error {
		if _, err := getWorkspace(r, in.WorkspaceId); err != nil {
			return err
		}
		ids, err := candidateIssues(r, in.WorkspaceId, f)
		if err != nil {
			return err
		}
		// The issues of a workspace are contiguous in the issues bucket, so
		// they are read in one scan instead of one point read per candidate.
		// A filter that selects a small share of the workspace (a team, a
		// state, ...) keeps the point reads, which are cheaper than scanning
		// every issue of the workspace.
		if len(ids) >= issueScanThreshold {
			want := make(map[string]struct{}, len(ids))
			for _, id := range ids {
				want[id] = struct{}{}
			}
			return kv.ScanJSON[issueHeader](r, bIssues, "", func(key string, h *issueHeader) error {
				if _, ok := want[key]; !ok {
					return nil
				}
				if h.WorkspaceId == in.WorkspaceId && matchIssueHeader(h, f, in) {
					headers = append(headers, h)
				}
				return nil
			})
		}
		for _, id := range ids {
			h, err := getIssueHeader(r, id)
			if err != nil {
				continue
			}
			if h.WorkspaceId == in.WorkspaceId && matchIssueHeader(h, f, in) {
				headers = append(headers, h)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sortIssueHeaders(headers, in.SortBy, in.SortOrder == "DESCENDING")
	if offset > len(headers) {
		return nil, types.NewValidationError("The NextToken value is not valid")
	}
	end := min(offset+limit, len(headers))
	page := make([]*Issue, 0, end-offset)
	err = e.view(func(r kv.Reader) error {
		for _, h := range headers[offset:end] {
			is, err := getIssueByID(r, h.IssueId)
			if err != nil {
				continue
			}
			page = append(page, is)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	next := ""
	if end < len(headers) {
		next = types.EncodeNextToken(end)
	}
	return &ListIssuesOutput{Issues: page, NextToken: next}, nil
}

// issueScanThreshold is the number of candidates above which ListIssues
// reads the issues bucket in one scan instead of one point read per issue.
const issueScanThreshold = 64

// issueHeader is the subset of Issue that filtering and sorting need. It is
// decoded from the stored issue JSON, which keeps list calls from paying for
// descriptions and other large fields.
type issueHeader struct {
	IssueId     string           `json:"IssueId"`
	WorkspaceId string           `json:"WorkspaceId"`
	TeamId      string           `json:"TeamId"`
	Title       string           `json:"Title"`
	Description string           `json:"Description"`
	Identifier  string           `json:"Identifier"`
	StateId     string           `json:"StateId"`
	StateType   string           `json:"StateType"`
	Priority    string           `json:"Priority"`
	AssigneeId  string           `json:"AssigneeId"`
	CreatorId   string           `json:"CreatorId"`
	LabelIds    []string         `json:"LabelIds"`
	ProjectId   string           `json:"ProjectId"`
	MilestoneId string           `json:"MilestoneId"`
	CycleId     string           `json:"CycleId"`
	ParentId    string           `json:"ParentId"`
	DueDate     string           `json:"DueDate"`
	SortOrder   float64          `json:"SortOrder"`
	CreatedAt   *types.Timestamp `json:"CreatedAt"`
	UpdatedAt   *types.Timestamp `json:"UpdatedAt"`
	ArchivedAt  *types.Timestamp `json:"ArchivedAt"`
}

func getIssueHeader(r kv.Reader, id string) (*issueHeader, error) {
	var h issueHeader
	if err := kv.GetJSON(r, bIssues, id, &h); err != nil {
		return nil, err
	}
	return &h, nil
}

// asIssue lends the header's fields to the shared filter code. It is only
// used once per candidate, never inside the sort.
func (h *issueHeader) asIssue() *Issue {
	return &Issue{
		IssueId: h.IssueId, WorkspaceId: h.WorkspaceId, TeamId: h.TeamId, Title: h.Title,
		Description: h.Description, Identifier: h.Identifier,
		StateId: h.StateId, StateType: h.StateType, Priority: h.Priority, AssigneeId: h.AssigneeId,
		CreatorId: h.CreatorId, LabelIds: h.LabelIds, ProjectId: h.ProjectId, MilestoneId: h.MilestoneId,
		CycleId: h.CycleId, ParentId: h.ParentId, DueDate: h.DueDate, SortOrder: h.SortOrder,
		CreatedAt: h.CreatedAt, UpdatedAt: h.UpdatedAt, ArchivedAt: h.ArchivedAt,
	}
}

func matchIssueHeader(h *issueHeader, f *IssueFilter, in *ListIssuesInput) bool {
	return matchIssue(h.asIssue(), f, in)
}

// sortIssueHeaders orders headers with the same rules as sortIssues,
// without building an Issue for every comparison.
func sortIssueHeaders(hs []*issueHeader, by string, desc bool) {
	sort.SliceStable(hs, func(i, j int) bool {
		a, b := hs[i], hs[j]
		c := headerCompare(a, b, by)
		if c == 0 {
			c = types.TimeOf(b.CreatedAt).Compare(types.TimeOf(a.CreatedAt))
			if c == 0 {
				c = strings.Compare(a.IssueId, b.IssueId)
			}
			return c < 0
		}
		if desc {
			return c > 0
		}
		return c < 0
	})
}

func headerCompare(a, b *issueHeader, by string) int {
	switch by {
	case SortPriority:
		return priorityRank(a.Priority) - priorityRank(b.Priority)
	case SortCreatedAt:
		return types.TimeOf(a.CreatedAt).Compare(types.TimeOf(b.CreatedAt))
	case SortUpdatedAt:
		return types.TimeOf(a.UpdatedAt).Compare(types.TimeOf(b.UpdatedAt))
	case SortDueDate:
		switch {
		case a.DueDate == b.DueDate:
			return 0
		case a.DueDate == "":
			return 1
		case b.DueDate == "":
			return -1
		}
		return strings.Compare(a.DueDate, b.DueDate)
	case SortTitle:
		return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	}
	switch {
	case a.SortOrder < b.SortOrder:
		return -1
	case a.SortOrder > b.SortOrder:
		return 1
	}
	return 0
}

// candidateIssues picks the most selective index for the filter.
func candidateIssues(r kv.Reader, wsID string, f *IssueFilter) ([]string, error) {
	switch {
	case f.ParentId != "":
		p, err := resolveIssueIn(r, wsID, f.ParentId)
		if err != nil {
			return nil, err
		}
		f.ParentId = p.IssueId
		return idxList(r, idxChildIssues, p.IssueId)
	case f.CycleId != "":
		return idxList(r, idxCycleIssues, f.CycleId)
	case f.MilestoneId != "":
		return idxList(r, idxMilestoneIssues, f.MilestoneId)
	case f.ProjectId != "":
		return idxList(r, idxProjectIssues, f.ProjectId)
	case len(f.TeamIds) > 0:
		return unionIndex(r, idxTeamIssues, f.TeamIds)
	case len(f.AssigneeIds) > 0:
		return unionIndex(r, idxAssigneeIssues, f.AssigneeIds)
	}
	return idxList(r, idxWsIssues, wsID)
}

func unionIndex(r kv.Reader, name string, scopes []string) ([]string, error) {
	var out []string
	for _, s := range dedupe(scopes) {
		ids, err := idxList(r, name, s)
		if err != nil {
			return nil, err
		}
		out = append(out, ids...)
	}
	return dedupe(out), nil
}

func matchIssue(is *Issue, f *IssueFilter, in *ListIssuesInput) bool {
	if is.ArchivedAt != nil && !in.IncludeArchived {
		return false
	}
	in1 := func(values []string, v string) bool { return len(values) == 0 || slices.Contains(values, v) }
	if !in1(f.TeamIds, is.TeamId) || !in1(f.StateIds, is.StateId) || !in1(f.StateTypes, is.StateType) ||
		!in1(f.AssigneeIds, is.AssigneeId) || !in1(f.CreatorIds, is.CreatorId) || !in1(f.Priorities, is.Priority) {
		return false
	}
	if f.Assigned != nil && (*f.Assigned != (is.AssigneeId != "")) {
		return false
	}
	if len(f.LabelIds) > 0 && !slices.ContainsFunc(f.LabelIds, func(l string) bool { return slices.Contains(is.LabelIds, l) }) {
		return false
	}
	if (f.ProjectId != "" && is.ProjectId != f.ProjectId) || (f.MilestoneId != "" && is.MilestoneId != f.MilestoneId) ||
		(f.CycleId != "" && is.CycleId != f.CycleId) || (f.ParentId != "" && is.ParentId != f.ParentId) {
		return false
	}
	if f.TopLevelOnly && is.ParentId != "" {
		return false
	}
	if f.DueBefore != "" && (is.DueDate == "" || is.DueDate > f.DueBefore) {
		return false
	}
	if f.DueAfter != "" && (is.DueDate == "" || is.DueDate < f.DueAfter) {
		return false
	}
	if q := lower(in.Query); q != "" {
		if !strings.Contains(strings.ToLower(is.Title), q) && !strings.Contains(strings.ToLower(is.Description), q) &&
			!strings.Contains(strings.ToLower(is.Identifier), q) {
			return false
		}
	}
	return true
}

func priorityRank(p string) int {
	if i := slices.Index(Priorities, p); i >= 0 {
		return i
	}
	return len(Priorities)
}

func sortIssues(issues []*Issue, by string, desc bool) {
	sort.SliceStable(issues, func(i, j int) bool { return issueBefore(issues[i], issues[j], by, desc) })
}

// issueBefore reports whether a sorts before b.
func issueBefore(a, b *Issue, by string, desc bool) bool {
	c := issueCompare(a, b, by)
	if c == 0 {
		c = types.TimeOf(b.CreatedAt).Compare(types.TimeOf(a.CreatedAt))
		if c == 0 {
			c = strings.Compare(a.IssueId, b.IssueId)
		}
		return c < 0
	}
	if desc {
		return c > 0
	}
	return c < 0
}

// issueCompare is the primary ordering of ListIssues; 0 means equal.
func issueCompare(a, b *Issue, by string) int {
	switch by {
	case SortPriority:
		return priorityRank(a.Priority) - priorityRank(b.Priority)
	case SortCreatedAt:
		return types.TimeOf(a.CreatedAt).Compare(types.TimeOf(b.CreatedAt))
	case SortUpdatedAt:
		return types.TimeOf(a.UpdatedAt).Compare(types.TimeOf(b.UpdatedAt))
	case SortDueDate:
		// Issues without a due date go last.
		switch {
		case a.DueDate == b.DueDate:
			return 0
		case a.DueDate == "":
			return 1
		case b.DueDate == "":
			return -1
		}
		return strings.Compare(a.DueDate, b.DueDate)
	case SortTitle:
		return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	}
	switch {
	case a.SortOrder < b.SortOrder:
		return -1
	case a.SortOrder > b.SortOrder:
		return 1
	}
	return 0
}

// BatchUpdateIssues applies the same update to up to 50 issues; each issue
// is updated in its own transaction and reported in Successful or Failed.
func (e *Engine) BatchUpdateIssues(ctx context.Context, in *BatchUpdateIssuesInput) (*BatchUpdateIssuesOutput, error) {
	if len(in.IssueIds) == 0 || len(in.IssueIds) > MaxBatchSize {
		return nil, types.NewValidationError("IssueIds must contain between 1 and %d entries", MaxBatchSize)
	}
	out := &BatchUpdateIssuesOutput{Successful: []*Issue{}, Failed: []BatchError{}}
	for _, id := range in.IssueIds {
		upd := in.Update
		upd.IssueId = id
		if in.WorkspaceId != "" {
			upd.WorkspaceId = in.WorkspaceId
		}
		res, err := e.UpdateIssue(ctx, &upd)
		if err != nil {
			ae := types.AsError(err)
			out.Failed = append(out.Failed, BatchError{Id: id, Code: ae.Code(), Message: ae.Message()})
			continue
		}
		out.Successful = append(out.Successful, res.Issue)
	}
	return out, nil
}

// ListIssueEvents returns an issue's activity history, oldest first.
func (e *Engine) ListIssueEvents(ctx context.Context, in *ListIssueEventsInput) (*ListIssueEventsOutput, error) {
	limit, err := types.PageLimit(in.MaxResults)
	if err != nil {
		return nil, err
	}
	// The activity of an issue is keyed by sequence number, so a page is one
	// short scan from the token. A token names the last event returned;
	// offset tokens are still accepted.
	after, isKey := types.DecodeKeyToken(in.NextToken)
	skip := 0
	if !isKey {
		skip, err = types.DecodeNextToken(in.NextToken)
		if err != nil {
			return nil, err
		}
	}
	var all []*IssueEvent
	next := ""
	lastKey := ""
	err = e.view(func(r kv.Reader) error {
		rec, err := resolveIssue(r, in.IssueId)
		if err != nil {
			return err
		}
		return r.Scan(bActivity, rec.IssueId+"/", func(en kv.Entry, _ func(string)) error {
			if after != "" && en.Key <= after {
				return nil
			}
			if skip > 0 {
				skip--
				return nil
			}
			if len(all) == limit {
				next = types.EncodeKeyToken(lastKey)
				return kv.ErrStopScan
			}
			var ev IssueEvent
			if err := json.Unmarshal(en.Value, &ev); err != nil {
				return fmt.Errorf("decoding %s/%s: %w", bActivity, en.Key, err)
			}
			all = append(all, &ev)
			lastKey = en.Key
			return nil
		})
	})
	if errors.Is(err, kv.ErrStopScan) {
		err = nil
	}
	if err != nil {
		return nil, err
	}
	return &ListIssueEventsOutput{Events: all, NextToken: next}, nil
}
