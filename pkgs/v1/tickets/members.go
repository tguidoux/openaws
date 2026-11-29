package tickets

import (
	"context"
	"errors"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// CreateMemberInput is the input of CreateMember.
type CreateMemberInput struct {
	WorkspaceId string `json:"WorkspaceId"`
	Email       string `json:"Email"`
	DisplayName string `json:"DisplayName,omitempty"`
	// Role is ADMIN, MEMBER (default) or GUEST.
	Role string `json:"Role,omitempty"`
	// Principal is the access key ID whose signed requests act as this member.
	Principal   string `json:"Principal,omitempty"`
	ClientToken string `json:"ClientToken,omitempty"`
}

// MemberOutput wraps a member.
type MemberOutput struct {
	Member *Member `json:"Member"`
}

// GetMemberInput is the input of GetMember and DeleteMember.
type GetMemberInput struct {
	MemberId string `json:"MemberId"`
}

// UpdateMemberInput is the input of UpdateMember. Nil members are unchanged.
type UpdateMemberInput struct {
	MemberId    string  `json:"MemberId"`
	Email       *string `json:"Email,omitempty"`
	DisplayName *string `json:"DisplayName,omitempty"`
	Role        *string `json:"Role,omitempty"`
	Principal   *string `json:"Principal,omitempty"`
	Active      *bool   `json:"Active,omitempty"`
}

// ListMembersInput is the input of ListMembers.
type ListMembersInput struct {
	WorkspaceId string `json:"WorkspaceId"`
	TeamId      string `json:"TeamId,omitempty"`
	ListInput
}

// ListMembersOutput is the output of ListMembers.
type ListMembersOutput struct {
	Members   []*Member `json:"Members"`
	NextToken string    `json:"NextToken,omitempty"`
}

var roles = []string{RoleAdmin, RoleMember, RoleGuest}

// CreateMember adds a member to a workspace.
func (e *Engine) CreateMember(ctx context.Context, in *CreateMemberInput) (*MemberOutput, error) {
	in.Email = lower(in.Email)
	if err := validateEmail(in.Email); err != nil {
		return nil, err
	}
	if in.Role == "" {
		in.Role = RoleMember
	}
	if err := validateEnum("role", in.Role, roles); err != nil {
		return nil, err
	}
	if in.DisplayName == "" {
		in.DisplayName = in.Email
	}
	if err := validateLength("displayName", in.DisplayName, MaxNameLength); err != nil {
		return nil, err
	}
	var out *Member
	err := e.update(func(w *txn) error {
		ws, err := getWorkspace(w, in.WorkspaceId)
		if err != nil {
			return err
		}
		if err := requireAdmin(ctx, w, ws.WorkspaceId); err != nil {
			return err
		}
		existing, commit, err := idempotent(w, "CreateMember", in.ClientToken, in)
		if err != nil {
			return err
		}
		if existing != "" {
			out, err = getMember(w, existing)
			return err
		}
		now := types.NewTimestamp(types.Now())
		m := &Member{
			MemberId: newID("mbr"), WorkspaceId: ws.WorkspaceId, Email: in.Email, DisplayName: in.DisplayName,
			Role: in.Role, Principal: in.Principal, Active: true, CreatedAt: now, UpdatedAt: now,
		}
		m.Arn = e.account.ARN(types.ResourceMember, m.MemberId)
		if err := uniqClaim(w, uniqEmail, ws.WorkspaceId, m.Email, m.MemberId, "Email"); err != nil {
			return err
		}
		if m.Principal != "" {
			if err := uniqClaim(w, uniqPrincipal, ws.WorkspaceId, m.Principal, m.MemberId, "Principal"); err != nil {
				return err
			}
		}
		if err := kv.PutJSON(w, bMembers, m.MemberId, m); err != nil {
			return err
		}
		if err := idxPut(w, idxWsMembers, ws.WorkspaceId, m.MemberId); err != nil {
			return err
		}
		out = m
		act, _ := actorID(ctx, w, ws.WorkspaceId)
		if err := w.emit(ws.WorkspaceId, EventResourceMember, "Created", m.Arn, act, m, nil); err != nil {
			return err
		}
		return commit(m.MemberId)
	})
	if err != nil {
		return nil, err
	}
	return &MemberOutput{Member: out}, nil
}

// GetMember returns a member.
func (e *Engine) GetMember(ctx context.Context, in *GetMemberInput) (*MemberOutput, error) {
	var out *Member
	err := e.view(func(r kv.Reader) error {
		var err error
		out, err = getMember(r, in.MemberId)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &MemberOutput{Member: out}, nil
}

// UpdateMember changes a member. Deactivated members keep their history but
// can no longer act (AccessDeniedException) or be assigned.
func (e *Engine) UpdateMember(ctx context.Context, in *UpdateMemberInput) (*MemberOutput, error) {
	var out *Member
	err := e.update(func(w *txn) error {
		m, err := getMember(w, in.MemberId)
		if err != nil {
			return err
		}
		if err := requireAdmin(ctx, w, m.WorkspaceId); err != nil {
			return err
		}
		changes := map[string]any{}
		if in.Email != nil && lower(*in.Email) != m.Email {
			email := lower(*in.Email)
			if err := validateEmail(email); err != nil {
				return err
			}
			if err := uniqClaim(w, uniqEmail, m.WorkspaceId, email, m.MemberId, "Email"); err != nil {
				return err
			}
			if err := uniqRelease(w, uniqEmail, m.WorkspaceId, m.Email); err != nil {
				return err
			}
			changes["Email"] = m.Email
			m.Email = email
		}
		if in.DisplayName != nil {
			if err := validateRequired("displayName", *in.DisplayName, MaxNameLength); err != nil {
				return err
			}
			changed(changes, "DisplayName", m.DisplayName, *in.DisplayName)
			m.DisplayName = *in.DisplayName
		}
		if in.Role != nil {
			if err := validateEnum("role", *in.Role, roles); err != nil {
				return err
			}
			changed(changes, "Role", m.Role, *in.Role)
			m.Role = *in.Role
		}
		if in.Principal != nil && *in.Principal != m.Principal {
			if *in.Principal != "" {
				if err := uniqClaim(w, uniqPrincipal, m.WorkspaceId, *in.Principal, m.MemberId, "Principal"); err != nil {
					return err
				}
			}
			if err := uniqRelease(w, uniqPrincipal, m.WorkspaceId, m.Principal); err != nil {
				return err
			}
			changes["Principal"] = m.Principal
			m.Principal = *in.Principal
		}
		if in.Active != nil {
			changed(changes, "Active", m.Active, *in.Active)
			m.Active = *in.Active
		}
		m.UpdatedAt = types.NewTimestamp(types.Now())
		if err := kv.PutJSON(w, bMembers, m.MemberId, m); err != nil {
			return err
		}
		out = m
		act, _ := actorID(ctx, w, m.WorkspaceId)
		return w.emit(m.WorkspaceId, EventResourceMember, "Updated", m.Arn, act, m, changes)
	})
	if err != nil {
		return nil, err
	}
	return &MemberOutput{Member: out}, nil
}

// DeleteMember removes a member from the workspace and its teams. Issues
// assigned to the member become unassigned.
func (e *Engine) DeleteMember(ctx context.Context, in *GetMemberInput) error {
	return e.update(func(w *txn) error {
		m, err := getMember(w, in.MemberId)
		if err != nil {
			return err
		}
		if err := requireAdmin(ctx, w, m.WorkspaceId); err != nil {
			return err
		}
		act, _ := actorID(ctx, w, m.WorkspaceId)
		assigned, err := idxList(w, idxAssigneeIssues, m.MemberId)
		if err != nil {
			return err
		}
		for _, issueID := range assigned {
			is, err := getIssueByID(w, issueID)
			if err != nil {
				continue
			}
			assignee := ""
			if _, err := w.applyIssueUpdate(ctx, is, &UpdateIssueInput{AssigneeId: &assignee}, act); err != nil {
				return err
			}
		}
		teams, err := loadAll[Team](w, bTeams, idxWsTeams, m.WorkspaceId, "Team")
		if err != nil {
			return err
		}
		for _, t := range teams {
			if idx := indexOf(t.MemberIds, m.MemberId); idx >= 0 {
				t.MemberIds = append(t.MemberIds[:idx], t.MemberIds[idx+1:]...)
				if err := kv.PutJSON(w, bTeams, t.TeamId, t); err != nil {
					return err
				}
			}
		}
		if err := w.emit(m.WorkspaceId, EventResourceMember, "Deleted", m.Arn, act, m, nil); err != nil {
			return err
		}
		return deleteMemberTx(w, m.MemberId)
	})
}

func deleteMemberTx(w *txn, memberID string) error {
	m, err := getMember(w, memberID)
	if errors.Is(err, kv.ErrNotFound) || types.IsCode(err, types.ErrResourceNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := uniqRelease(w, uniqEmail, m.WorkspaceId, m.Email); err != nil {
		return err
	}
	if err := uniqRelease(w, uniqPrincipal, m.WorkspaceId, m.Principal); err != nil {
		return err
	}
	if err := idxDelete(w, idxWsMembers, m.WorkspaceId, m.MemberId); err != nil {
		return err
	}
	return w.Delete(bMembers, m.MemberId)
}

// ListMembers lists the members of a workspace (or of one team), sorted by name.
func (e *Engine) ListMembers(ctx context.Context, in *ListMembersInput) (*ListMembersOutput, error) {
	var all []*Member
	err := e.view(func(r kv.Reader) error {
		if _, err := getWorkspace(r, in.WorkspaceId); err != nil {
			return err
		}
		var err error
		all, err = loadAll[Member](r, bMembers, idxWsMembers, in.WorkspaceId, "Member")
		if err != nil || in.TeamId == "" {
			return err
		}
		t, err := getTeam(r, in.TeamId)
		if err != nil {
			return err
		}
		filtered := all[:0]
		for _, m := range all {
			if indexOf(t.MemberIds, m.MemberId) >= 0 {
				filtered = append(filtered, m)
			}
		}
		all = filtered
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(all, func(i, j int) bool { return lower(all[i].DisplayName) < lower(all[j].DisplayName) })
	page, next, err := types.Paginate(all, in.NextToken, in.MaxResults)
	if err != nil {
		return nil, err
	}
	return &ListMembersOutput{Members: page, NextToken: next}, nil
}

// requireMember checks that memberID is an active member of the workspace.
func requireMember(r kv.Reader, wsID, memberID, field string) error {
	m, err := getMember(r, memberID)
	if err != nil {
		return types.NewValidationError("%s %s is not a member of workspace %s", field, memberID, wsID)
	}
	if m.WorkspaceId != wsID {
		return types.NewValidationError("%s %s is not a member of workspace %s", field, memberID, wsID)
	}
	if !m.Active {
		return types.NewValidationError("%s %s is deactivated", field, memberID)
	}
	return nil
}

func indexOf(values []string, v string) int {
	for i, x := range values {
		if x == v {
			return i
		}
	}
	return -1
}
