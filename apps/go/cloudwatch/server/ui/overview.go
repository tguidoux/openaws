package ui

import (
	"context"
	"sort"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/server/admin"
)

// Overview is OpenCloudWatch's summary on the console home for the default
// account: alarm and dashboard counts, the alarms in ALARM (then those with
// insufficient data) and the latest alarm history items.
func Overview(engine *cloudwatch.Engine, account string) admin.OverviewFunc {
	return func(context.Context) (*admin.Overview, error) {
		alarms, err := engine.AllAlarms(account)
		if err != nil {
			return nil, err
		}
		dashboards := 0
		for token := ""; ; {
			page, next, err := engine.ListDashboards(account, "", token, 1000)
			if err != nil {
				return nil, err
			}
			dashboards += len(page)
			if next == "" {
				break
			}
			token = next
		}
		inAlarm := 0
		var attention []admin.OverviewItem
		for _, a := range alarms {
			if a.StateValue != cloudwatch.StateAlarm && a.StateValue != cloudwatch.StateInsufficientData {
				continue
			}
			item := admin.OverviewItem{Title: a.Name, Detail: a.StateReason, Href: alarmHref(account, a.Name), Time: a.StateTransitioned, Tone: "warning"}
			if a.StateValue == cloudwatch.StateAlarm {
				inAlarm++
				item.Tone = "danger"
			}
			attention = append(attention, item)
		}
		// ALARM before INSUFFICIENT_DATA, then the most recent transition first.
		sort.SliceStable(attention, func(i, j int) bool {
			if attention[i].Tone != attention[j].Tone {
				return attention[i].Tone == "danger"
			}
			return attention[i].Time.After(attention[j].Time)
		})
		items, _, err := engine.DescribeAlarmHistory(account, cloudwatch.HistoryFilter{}, "", admin.OverviewLimit)
		if err != nil {
			return nil, err
		}
		recent := make([]admin.OverviewItem, 0, len(items))
		for i, e := range AlarmHistoryEntries(items) {
			recent = append(recent, admin.OverviewItem{Title: items[i].AlarmName + ": " + e.Title, Href: alarmHref(account, items[i].AlarmName), Tone: e.Tone, Time: e.Time})
		}
		return &admin.Overview{
			Stats: []admin.OverviewStat{
				{Label: "Alarms", Value: len(alarms), Href: "/alarms"},
				{Label: "In alarm", Value: inAlarm, Href: "/alarms"},
				{Label: "Dashboards", Value: dashboards, Href: "/dashboards"},
			},
			Attention: attention,
			Recent:    recent,
		}, nil
	}
}
