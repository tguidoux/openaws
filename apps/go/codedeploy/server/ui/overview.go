package ui

import (
	"context"
	"fmt"
	"net/url"

	"github.com/tguidoux/openaws/pkgs/v1/codedeploy"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
)

// Overview is OpenCodeDeploy's summary on the console home: application and
// deployment counts, the deployments waiting for approval (soonest deadline
// first) and the latest deployments.
func Overview(engine *codedeploy.Engine) admin.OverviewFunc {
	return func(context.Context) (*admin.Overview, error) {
		apps, err := engine.ListApplications()
		if err != nil {
			return nil, err
		}
		waiting, err := engine.ListDeploymentsAwaitingApproval()
		if err != nil {
			return nil, err
		}
		all, err := engine.ListDeployments("", "", nil)
		if err != nil {
			return nil, err
		}
		inProgress := 0
		for _, d := range all {
			if d.Status == codedeploy.DeploymentInProgress {
				inProgress++
			}
		}
		attention := make([]admin.OverviewItem, 0, len(waiting))
		for _, d := range waiting {
			item := admin.OverviewItem{
				Title:  fmt.Sprintf("%s / %s waits for approval", d.ApplicationName, d.DeploymentGroupName),
				Detail: "Deployment " + d.DeploymentId,
				Href:   deploymentHref(d), Tone: "warning",
			}
			if d.ReadyUntil != nil {
				item.Detail += " stops at " + d.ReadyUntil.Local().Format("2006-01-02 15:04") + " unless approved"
			}
			attention = append(attention, item)
		}
		recent := make([]admin.OverviewItem, 0, admin.OverviewLimit)
		for _, d := range all {
			if len(recent) == admin.OverviewLimit {
				break
			}
			item := admin.OverviewItem{
				Title: fmt.Sprintf("%s / %s: %s", d.ApplicationName, d.DeploymentGroupName, d.Status),
				Href:  deploymentHref(d), Tone: deploymentTone(d.Status),
			}
			if d.CreateTime != nil {
				item.Time = d.CreateTime.Time
			}
			recent = append(recent, item)
		}
		return &admin.Overview{
			Stats: []admin.OverviewStat{
				{Label: "Applications", Value: len(apps), Href: "/"},
				{Label: "Waiting for approval", Value: len(waiting), Href: "/"},
				{Label: "In progress", Value: inProgress, Href: "/"},
			},
			Attention: attention,
			Recent:    recent,
		}, nil
	}
}

func deploymentHref(d codedeploy.Deployment) string {
	return "/apps/" + url.PathEscape(d.ApplicationName) + "/groups/" + url.PathEscape(d.DeploymentGroupName) +
		"/deployments/" + url.PathEscape(d.DeploymentId)
}
