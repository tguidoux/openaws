package ui

import (
	"context"
	"net/url"

	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/commands"
	"github.com/tguidoux/openaws/pkgs/v1/ssm/instances"
)

// Overview is OpenSSM's summary on the console home: parameter, instance and
// session counts, the managed instances that lost their connection, and the
// latest Run Command invocations.
func Overview(deps Deps) admin.OverviewFunc {
	return func(ctx context.Context) (*admin.Overview, error) {
		counts, err := deps.Parameters.Counts()
		if err != nil {
			return nil, err
		}
		params := 0
		for _, n := range counts {
			params += n
		}
		var fleet []*instances.InstanceInformation
		for token := ""; ; {
			out, err := deps.Instances.DescribeInstanceInformation(ctx, &instances.DescribeInstanceInformationInput{MaxResults: 50, NextToken: token})
			if err != nil {
				return nil, err
			}
			fleet = append(fleet, out.InstanceInformationList...)
			if out.NextToken == "" {
				break
			}
			token = out.NextToken
		}
		var attention []admin.OverviewItem
		for _, in := range fleet {
			if in.PingStatus != instances.PingConnectionLost {
				continue
			}
			item := admin.OverviewItem{Title: in.InstanceID + " lost its connection", Detail: in.PlatformName, Href: "/instances", Tone: "warning"}
			if in.LastPingDateTime != nil {
				item.Time = in.LastPingDateTime.Time
			}
			attention = append(attention, item)
		}
		sessions, err := deps.Sessions.CountActive()
		if err != nil {
			return nil, err
		}
		cmds, err := deps.Commands.List(ctx, &commands.ListCommandsInput{MaxResults: admin.OverviewLimit})
		if err != nil {
			return nil, err
		}
		recent := make([]admin.OverviewItem, 0, len(cmds.Commands))
		for _, c := range cmds.Commands {
			item := admin.OverviewItem{Title: c.DocumentName + ": " + c.Status, Detail: c.Comment,
				Href: "/command?id=" + url.QueryEscape(c.CommandID), Tone: commandTone(c.Status)}
			if c.RequestedDateTime != nil {
				item.Time = c.RequestedDateTime.Time
			}
			recent = append(recent, item)
		}
		return &admin.Overview{
			Stats: []admin.OverviewStat{
				{Label: "Parameters", Value: params, Href: "/parameters"},
				{Label: "Managed instances", Value: len(fleet), Href: "/instances"},
				{Label: "Active sessions", Value: sessions, Href: "/sessions"},
			},
			Attention: attention,
			Recent:    recent,
		}, nil
	}
}

func commandTone(status string) string {
	switch status {
	case commands.StatusSuccess:
		return "ok"
	case commands.StatusFailed, commands.StatusTimedOut:
		return "danger"
	case commands.StatusCancelled:
		return "warning"
	}
	return ""
}
