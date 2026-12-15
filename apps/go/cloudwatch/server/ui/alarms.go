package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

type alarmRow struct {
	Href           string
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
			Href: alarmHref(account, a.Name),
			Name: a.Name, Description: a.Description, State: a.StateValue, Badge: stateBadge(a.StateValue),
			ActionsEnabled: a.ActionsEnabled, Condition: alarmCondition(a),
			Dimensions: NewDimensionChips(a.Dimensions, account, a.Namespace, ""), Reason: a.StateReason, Updated: ago(a.StateUpdated),
		})
	}
	p.Data = map[string]any{"Alarms": rows}
	s.render(w, "alarms.html", p)
}

// alarmHref is the alarm detail page. Alarm names may hold any character, so
// the name travels in the query string.
func alarmHref(account, name string) string {
	return "/alarm?" + url.Values{"account": {account}, "name": {name}}.Encode()
}

// alarmHistoryLimit is how many history items the alarm page shows (the
// engine keeps the latest 100 per alarm).
const alarmHistoryLimit = 50

// alarm is the alarm detail page: its configuration, current state and the
// history the engine records (state changes, configuration updates and the
// actions it would have run).
func (s *server) alarm(w http.ResponseWriter, r *http.Request) {
	account, accounts := s.account(r)
	name := r.URL.Query().Get("name")
	p := &page{Page: &sharedui.Page{Title: name, Nav: "alarms", Crumbs: []sharedui.NavLink{{Href: "/alarms", Text: "Alarms"}}},
		Account: account, Accounts: accounts}
	a, err := s.opts.Engine.GetAlarm(account, name)
	if err != nil || name == "" {
		w.WriteHeader(http.StatusNotFound)
		p.Title = "Alarm not found"
		p.Error = "Alarm " + strconv.Quote(name) + " does not exist in account " + account + "."
		p.Data = map[string]any{}
		s.render(w, "alarm.html", p)
		return
	}
	items, _, err := s.opts.Engine.DescribeAlarmHistory(account, cloudwatch.HistoryFilter{AlarmName: name}, "", alarmHistoryLimit)
	if err != nil {
		p.Error = err.Error()
	}
	p.Data = map[string]any{
		"Alarm": a, "Badge": stateBadge(a.StateValue), "Condition": alarmCondition(*a),
		"Dimensions": NewDimensionChips(a.Dimensions, account, a.Namespace, ""),
		"History":    AlarmHistoryEntries(items),
	}
	s.render(w, "alarm.html", p)
}

// AlarmHistoryEntries turns alarm history items into timeline entries: state
// changes take the tone of the new state, recorded actions are flagged as not
// delivered, configuration updates stay neutral.
func AlarmHistoryEntries(items []cloudwatch.AlarmHistoryItem) []sharedui.HistoryEntry {
	out := make([]sharedui.HistoryEntry, 0, len(items))
	for _, it := range items {
		e := sharedui.HistoryEntry{Time: it.Timestamp, Title: it.HistorySummary, Source: sharedui.Humanize(historyTypeLabel(it.HistoryItemType))}
		switch it.HistoryItemType {
		case cloudwatch.HistoryStateUpdate:
			state, reason := newStateOf(it.HistoryData)
			e.Tone, e.Detail = toneOf(state), reason
		case cloudwatch.HistoryAction:
			e.Tone = "warning"
		}
		out = append(out, e)
	}
	return out
}

func historyTypeLabel(t string) string {
	switch t {
	case cloudwatch.HistoryStateUpdate:
		return "state change"
	case cloudwatch.HistoryConfigurationUpdate:
		return "configuration change"
	case cloudwatch.HistoryAction:
		return "action"
	}
	return t
}

func toneOf(state string) string {
	switch state {
	case cloudwatch.StateOK:
		return "ok"
	case cloudwatch.StateAlarm:
		return "danger"
	case cloudwatch.StateInsufficientData:
		return "warning"
	}
	return ""
}

type historyState struct {
	NewState struct {
		StateValue  string `json:"stateValue"`
		StateReason string `json:"stateReason"`
	} `json:"newState"`
}

// newStateOf reads the new state and its reason from a StateUpdate item's
// HistoryData.
func newStateOf(data string) (state, reason string) {
	var h historyState
	_ = json.Unmarshal([]byte(data), &h)
	return h.NewState.StateValue, h.NewState.StateReason
}
