package ui

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

type alarmRow struct {
	Name           string
	Description    string
	State          string
	Badge          string
	ActionsEnabled bool
	Condition      string
	Dimensions     DimensionChips
	Reason         string
	Updated        string
}

var operatorSymbols = map[string]string{
	"GreaterThanOrEqualToThreshold":            ">=",
	"GreaterThanThreshold":                     ">",
	"LessThanThreshold":                        "<",
	"LessThanOrEqualToThreshold":               "<=",
	"LessThanLowerOrGreaterThanUpperThreshold": "outside band",
	"LessThanLowerThreshold":                   "< lower band",
	"GreaterThanUpperThreshold":                "> upper band",
}

func alarmCondition(a cloudwatch.Alarm) string {
	subject := ""
	if a.MetricName != "" {
		subject = fmt.Sprintf("%s(%s/%s, %ds)", a.Statistic+a.ExtendedStatistic, a.Namespace, a.MetricName, a.Period)
	} else {
		for _, q := range a.Metrics {
			if (q.ReturnData == nil || *q.ReturnData) && q.ID != a.ThresholdMetricID {
				subject = q.ID
				if q.Expression != "" {
					subject = q.Expression
				}
			}
		}
	}
	th := a.ThresholdMetricID
	if a.Threshold != nil {
		th = strconv.FormatFloat(*a.Threshold, 'f', -1, 64)
	}
	dp := a.EvaluationPeriods
	if a.DatapointsToAlarm != nil {
		dp = *a.DatapointsToAlarm
	}
	return strings.TrimSpace(fmt.Sprintf("%s %s %s for %d of %d periods", subject, operatorSymbols[a.ComparisonOperator], th, dp, a.EvaluationPeriods))
}

func stateBadge(state string) string {
	switch state {
	case cloudwatch.StateOK:
		return "badge-success"
	case cloudwatch.StateAlarm:
		return "badge-danger"
	}
	return "badge-warning"
}

func (s *server) alarms(w http.ResponseWriter, r *http.Request) {
	account, accounts := s.account(r)
	p := &page{Page: &sharedui.Page{Title: "Alarms", Nav: "alarms"}, Account: account, Accounts: accounts}
	all, err := s.opts.Engine.AllAlarms(account)
	if err != nil {
		p.Error = sharedui.MessageOf(err)
	}
	rows := make([]alarmRow, 0, len(all))
	for _, a := range all {
		rows = append(rows, alarmRow{
			Name: a.Name, Description: a.Description, State: a.StateValue, Badge: stateBadge(a.StateValue),
			ActionsEnabled: a.ActionsEnabled, Condition: alarmCondition(a),
			Dimensions: NewDimensionChips(a.Dimensions, account, a.Namespace, ""), Reason: a.StateReason, Updated: ago(a.StateUpdated),
		})
	}
	p.Data = map[string]any{"Alarms": rows}
	s.render(w, "alarms.html", p)
}
