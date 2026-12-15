package ui

import (
	"fmt"
	"html/template"
	"regexp"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/tickets"
)

var hexColorRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// safeColor returns a validated #rrggbb color usable in style attributes,
// or the shared muted token when the stored value is not one.
func safeColor(c string) template.CSS {
	if hexColorRe.MatchString(c) {
		return template.CSS(c)
	}
	return template.CSS("var(--ink-muted)")
}

// EventText describes an activity entry ("changed status from Todo to Done").
func (a *appContext) EventText(ev *tickets.IssueEvent) string {
	switch ev.Type {
	case tickets.EventCreated:
		return "created the issue"
	case tickets.EventArchived:
		return "archived the issue"
	case tickets.EventUnarchived:
		return "restored the issue"
	case tickets.EventRelationAdded:
		return fmt.Sprintf("marked this issue as %s %s", strings.ToLower(relationName(ev.Field)), ev.ToValue)
	case tickets.EventRelationRemoved:
		return fmt.Sprintf("removed the %s relation with %s", strings.ToLower(relationName(ev.Field)), ev.FromValue)
	}
	from, to := ev.FromValue, ev.ToValue
	name := func(field, v string) string {
		if v == "" {
			return "none"
		}
		switch field {
		case "StateId":
			if s := a.StateByID[v]; s != nil {
				return s.Name
			}
		case "AssigneeId":
			if n := a.MemberName(v); n != "" {
				return n
			}
		case "Priority":
			return priorityLabel(v)
		case "ProjectId":
			if p := a.ProjectByID[v]; p != nil {
				return p.Name
			}
		case "TeamId":
			if t := a.TeamByID[v]; t != nil {
				return t.Name
			}
		case "DueDate":
			return fmtDate(v)
		}
		return v
	}
	switch ev.Field {
	case "Title":
		return fmt.Sprintf("renamed the issue from %q", from)
	case "Description":
		return "updated the description"
	case "AssigneeId":
		if to == "" {
			return "unassigned " + name("AssigneeId", from)
		}
		if from == "" {
			return "assigned the issue to " + name("AssigneeId", to)
		}
	case "LabelIds":
		return a.labelChangeText(from, to)
	case "ParentId":
		if to == "" {
			return "removed the parent issue"
		}
		return "set the parent issue"
	case "CycleId":
		if to == "" {
			return "removed the issue from its cycle"
		}
		return "moved the issue to a cycle"
	case "MilestoneId":
		if to == "" {
			return "removed the milestone"
		}
		return "set the milestone"
	}
	label := map[string]string{
		"StateId": "status", "AssigneeId": "assignee", "Priority": "priority", "ProjectId": "project",
		"Estimate": "estimate", "DueDate": "due date", "TeamId": "team",
	}[ev.Field]
	if label == "" {
		label = strings.ToLower(ev.Field)
	}
	return fmt.Sprintf("changed %s from %s to %s", label, name(ev.Field, from), name(ev.Field, to))
}

func (a *appContext) labelChangeText(from, to string) string {
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(s, ",")
	}
	old, cur := split(from), split(to)
	labelName := func(id string) string {
		if l := a.LabelByID[id]; l != nil {
			return l.Name
		}
		return "a deleted label"
	}
	var added, removed []string
	for _, id := range cur {
		if !contains(old, id) {
			added = append(added, labelName(id))
		}
	}
	for _, id := range old {
		if !contains(cur, id) {
			removed = append(removed, labelName(id))
		}
	}
	var parts []string
	if len(added) > 0 {
		parts = append(parts, "added "+strings.Join(added, ", "))
	}
	if len(removed) > 0 {
		parts = append(parts, "removed "+strings.Join(removed, ", "))
	}
	if len(parts) == 0 {
		return "reordered labels"
	}
	return strings.Join(parts, " and ") + " label(s)"
}

func contains(values []string, v string) bool {
	for _, x := range values {
		if x == v {
			return true
		}
	}
	return false
}
