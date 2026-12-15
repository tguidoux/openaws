package ui

import (
	"context"
	"fmt"

	"github.com/tguidoux/openaws/pkgs/v1/flags"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
)

// Overview is OpenFlags' summary on the console home: application and
// environment counts, the environments being deployed or rolled back, and the
// latest audit log events.
func Overview(engine *flags.Engine) admin.OverviewFunc {
	return func(context.Context) (*admin.Overview, error) {
		apps, err := allApps(engine)
		if err != nil {
			return nil, err
		}
		envCount := 0
		var attention []admin.OverviewItem
		for _, app := range apps {
			envs, err := allEnvironments(engine, app.Id)
			if err != nil {
				return nil, err
			}
			envCount += len(envs)
			for _, env := range envs {
				item := admin.OverviewItem{Title: fmt.Sprintf("%s / %s", app.Name, env.Name), Href: "/apps/" + app.Id + "/environments/" + env.Id}
				switch env.State {
				case flags.EnvDeploying:
					item.Detail, item.Tone = "Deployment in progress", "info"
				case flags.EnvRollingBack:
					item.Detail, item.Tone = "Rolling back", "danger"
				case flags.EnvRolledBack:
					item.Detail, item.Tone = "Last deployment rolled back", "warning"
				default:
					continue
				}
				attention = append(attention, item)
			}
		}
		events, err := engine.ListAudit(flags.AuditFilter{Limit: admin.OverviewLimit})
		if err != nil {
			return nil, err
		}
		recent := make([]admin.OverviewItem, 0, len(events))
		for i, e := range AuditHistoryEntries(events) {
			item := admin.OverviewItem{Title: e.Title, Tone: e.Tone, Time: e.Time, Href: "/audit"}
			if id := events[i].ApplicationId; id != "" && events[i].Action != "DeleteApplication" {
				item.Href = "/apps/" + id
			}
			recent = append(recent, item)
		}
		return &admin.Overview{
			Stats: []admin.OverviewStat{
				{Label: "Applications", Value: len(apps), Href: "/"},
				{Label: "Environments", Value: envCount, Href: "/"},
			},
			Attention: attention,
			Recent:    recent,
		}, nil
	}
}

func allApps(engine *flags.Engine) ([]flags.Application, error) {
	var out []flags.Application
	for token := ""; ; {
		page, err := engine.ListApplications(50, token)
		if err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.NextToken == "" {
			return out, nil
		}
		token = page.NextToken
	}
}

func allEnvironments(engine *flags.Engine, appID string) ([]flags.Environment, error) {
	var out []flags.Environment
	for token := ""; ; {
		page, err := engine.ListEnvironments(appID, 50, token)
		if err != nil {
			return nil, err
		}
		out = append(out, page.Items...)
		if page.NextToken == "" {
			return out, nil
		}
		token = page.NextToken
	}
}
