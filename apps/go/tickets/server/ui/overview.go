package ui

import (
	"context"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
	"github.com/tguidoux/openaws/pkgs/v1/tickets"
)

// Overview is OpenTickets' summary on the console home: workspace and open
// issue counts, the urgent open issues, and the latest updated issues.
func Overview(engine *tickets.Engine) admin.OverviewFunc {
	return func(ctx context.Context) (*admin.Overview, error) {
		workspaces, err := engine.ListWorkspaces(ctx, &tickets.ListInput{MaxResults: 100})
		if err != nil {
			return nil, err
		}
		open, started := 0, 0
		var attention, recent []admin.OverviewItem
		for _, ws := range workspaces.Workspaces {
			base := "/w/" + ws.UrlKey
			var issues []*tickets.Issue
			for token := ""; ; {
				out, err := engine.ListIssues(ctx, &tickets.ListIssuesInput{WorkspaceId: ws.WorkspaceId,
					Filter:    &tickets.IssueFilter{StateTypes: []string{tickets.StateBacklog, tickets.StateUnstarted, tickets.StateStarted}},
					SortBy:    tickets.SortUpdatedAt,
					SortOrder: "DESCENDING",
					ListInput: tickets.ListInput{MaxResults: 100, NextToken: token}})
				if err != nil {
					return nil, err
				}
				issues = append(issues, out.Issues...)
				if out.NextToken == "" {
					break
				}
				token = out.NextToken
			}
			open += len(issues)
			for i, is := range issues {
				item := admin.OverviewItem{Title: is.Identifier + " " + is.Title, Href: base + "/issue/" + is.Identifier}
				if is.UpdatedAt != nil {
					item.Time = is.UpdatedAt.Time
				}
				if is.StateType == tickets.StateStarted {
					started++
				}
				if is.Priority == tickets.PriorityUrgent {
					item.Tone, item.Detail = "danger", "Urgent, "+stateWord(is.StateType)
					attention = append(attention, item)
				}
				if i < admin.OverviewLimit {
					item.Detail = "Updated, " + stateWord(is.StateType)
					recent = append(recent, item)
				}
			}
		}
		// The latest updates of every workspace, newest first.
		sort.SliceStable(recent, func(i, j int) bool { return recent[i].Time.After(recent[j].Time) })
		return &admin.Overview{
			Stats: []admin.OverviewStat{
				{Label: "Workspaces", Value: len(workspaces.Workspaces), Href: "/"},
				{Label: "Open issues", Value: open, Href: "/"},
				{Label: "In progress", Value: started, Href: "/"},
			},
			Attention: attention,
			Recent:    recent,
		}, nil
	}
}

func stateWord(stateType string) string {
	switch stateType {
	case tickets.StateBacklog:
		return "in backlog"
	case tickets.StateUnstarted:
		return "not started"
	case tickets.StateStarted:
		return "in progress"
	}
	return ""
}
