package tests

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
)

const alarmAccount = "111111111111"

func f64(v float64) *float64 { return &v }
func intp(v int) *int        { return &v }

func cpuAlarm(name string) cloudwatch.Alarm {
	return cloudwatch.Alarm{
		Name: name, Description: "CPU too high", ActionsEnabled: true,
		AlarmActions: []string{"arn:aws:sns:us-east-1:111111111111:ops"},
		Namespace:    "App", MetricName: "CPU", Statistic: "Average",
		Dimensions: []model.Dimension{{Name: "host", Value: "a"}},
		Period:     60, EvaluationPeriods: 3, Threshold: f64(80), ComparisonOperator: "GreaterThanThreshold",
	}
}

func newAlarmEngine(t *testing.T) (*cloudwatch.Engine, *clock) {
	c := &clock{time.Date(2026, 1, 1, 12, 0, 30, 0, time.UTC)}
	return cloudwatch.New(memory.New(), cloudwatch.Options{Now: c.now, Region: "eu-west-1"}), c
}

// putMinutes stores one CPU value per minute, the last one in the minute before now.
func putMinutes(t *testing.T, e *cloudwatch.Engine, now time.Time, values ...float64) {
	t.Helper()
	end := now.Truncate(time.Minute)
	var data []model.Datum
	for i, v := range values {
		ts := end.Add(-time.Duration(len(values)-i) * time.Minute).Add(5 * time.Second)
		data = append(data, model.Datum{Metric: cpu("a"), Timestamp: ts, Agg: model.SingleValue(v, ts)})
	}
	_, err := e.Put(context.Background(), alarmAccount, data)
	require.NoError(t, err)
}

func apiCode(err error) string {
	var ae *cloudwatch.APIError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func TestAlarmCRUD(t *testing.T) {
	e, c := newAlarmEngine(t)
	in := cpuAlarm("cpu-high")
	in.Tags = []cloudwatch.Tag{{Key: "team", Value: "core"}}
	created, err := e.PutMetricAlarm(alarmAccount, in)
	require.NoError(t, err)
	assert.True(t, created)

	a, err := e.GetAlarm(alarmAccount, "cpu-high")
	require.NoError(t, err)
	assert.Equal(t, "arn:aws:cloudwatch:eu-west-1:111111111111:alarm:cpu-high", a.ARN)
	assert.Equal(t, cloudwatch.StateInsufficientData, a.StateValue)
	assert.Equal(t, "Unchecked: Initial alarm creation", a.StateReason)
	assert.Equal(t, in.Dimensions, a.Dimensions)
	assert.Equal(t, 80.0, *a.Threshold)

	// Update keeps state and tags.
	c.t = c.t.Add(time.Minute)
	upd := cpuAlarm("cpu-high")
	upd.Threshold = f64(90)
	upd.DatapointsToAlarm = intp(2)
	created, err = e.PutMetricAlarm(alarmAccount, upd)
	require.NoError(t, err)
	assert.False(t, created)
	a, err = e.GetAlarm(alarmAccount, "cpu-high")
	require.NoError(t, err)
	assert.Equal(t, 90.0, *a.Threshold)
	assert.Equal(t, 2, *a.DatapointsToAlarm)
	assert.Equal(t, []cloudwatch.Tag{{Key: "team", Value: "core"}}, a.Tags)
	assert.True(t, a.ConfigUpdated.After(a.StateUpdated))

	_, err = e.PutMetricAlarm(alarmAccount, cpuAlarm("other"))
	require.NoError(t, err)
	page, next, err := e.DescribeAlarms(alarmAccount, cloudwatch.AlarmFilter{}, "", 1)
	require.NoError(t, err)
	require.Len(t, page, 1)
	assert.Equal(t, "cpu-high", page[0].Name)
	page, next, err = e.DescribeAlarms(alarmAccount, cloudwatch.AlarmFilter{}, next, 1)
	require.NoError(t, err)
	assert.Equal(t, "other", page[0].Name)
	assert.Empty(t, next)

	page, _, err = e.DescribeAlarms(alarmAccount, cloudwatch.AlarmFilter{NamePrefix: "cpu"}, "", 50)
	require.NoError(t, err)
	assert.Len(t, page, 1)
	page, _, err = e.DescribeAlarms(alarmAccount, cloudwatch.AlarmFilter{ActionPrefix: "arn:aws:sns"}, "", 50)
	require.NoError(t, err)
	assert.Len(t, page, 2)
	page, _, err = e.DescribeAlarms("222222222222", cloudwatch.AlarmFilter{}, "", 50)
	require.NoError(t, err)
	assert.Empty(t, page)

	forMetric, err := e.AlarmsForMetric(alarmAccount, "App", "CPU", []model.Dimension{{Name: "host", Value: "a"}}, "", "", 0, "")
	require.NoError(t, err)
	assert.Len(t, forMetric, 2)

	// Deleting a missing alarm fails and deletes nothing.
	err = e.DeleteAlarms(alarmAccount, []string{"cpu-high", "missing"})
	assert.Equal(t, cloudwatch.CodeResourceNotFound, apiCode(err))
	_, err = e.GetAlarm(alarmAccount, "cpu-high")
	require.NoError(t, err)
	require.NoError(t, e.DeleteAlarms(alarmAccount, []string{"cpu-high", "other"}))
	_, err = e.GetAlarm(alarmAccount, "cpu-high")
	assert.ErrorIs(t, err, kv.ErrNotFound)
}

func TestAlarmValidation(t *testing.T) {
	e, _ := newAlarmEngine(t)
	for name, tc := range map[string]struct {
		mutate func(*cloudwatch.Alarm)
		code   string
	}{
		"no name":           {func(a *cloudwatch.Alarm) { a.Name = "" }, cloudwatch.CodeMissingParameter},
		"no threshold":      {func(a *cloudwatch.Alarm) { a.Threshold = nil }, cloudwatch.CodeMissingParameter},
		"bad operator":      {func(a *cloudwatch.Alarm) { a.ComparisonOperator = "Bigger" }, cloudwatch.CodeValidationError},
		"bad period":        {func(a *cloudwatch.Alarm) { a.Period = 45 }, cloudwatch.CodeValidationError},
		"both statistics":   {func(a *cloudwatch.Alarm) { a.ExtendedStatistic = "p99" }, cloudwatch.CodeInvalidParameterCombination},
		"datapoints > eval": {func(a *cloudwatch.Alarm) { a.DatapointsToAlarm = intp(5) }, cloudwatch.CodeValidationError},
		"bad missing data":  {func(a *cloudwatch.Alarm) { a.TreatMissingData = "zero" }, cloudwatch.CodeValidationError},
		"bad action":        {func(a *cloudwatch.Alarm) { a.OKActions = []string{"not-an-arn"} }, cloudwatch.CodeValidationError},
		"metrics and metric": {func(a *cloudwatch.Alarm) {
			a.Metrics = []cloudwatch.AlarmQuery{{ID: "e1", Expression: "1"}}
		}, cloudwatch.CodeInvalidParameterCombination},
	} {
		a := cpuAlarm("x")
		tc.mutate(&a)
		_, err := e.PutMetricAlarm(alarmAccount, a)
		assert.Equal(t, tc.code, apiCode(err), name)
	}
}

func TestAlarmEvaluationTransitions(t *testing.T) {
	e, c := newAlarmEngine(t)
	_, err := e.PutMetricAlarm(alarmAccount, cpuAlarm("cpu"))
	require.NoError(t, err)

	putMinutes(t, e, c.t, 85, 90, 95)
	res, err := e.EvaluateAlarms()
	require.NoError(t, err)
	assert.Equal(t, cloudwatch.EvaluationResult{Evaluated: 1, Transitions: 1}, res)
	a, _ := e.GetAlarm(alarmAccount, "cpu")
	assert.Equal(t, cloudwatch.StateAlarm, a.StateValue)
	assert.Contains(t, a.StateReason, "Threshold Crossed: 3 out of the last 3 datapoints")
	assert.Contains(t, a.StateReasonData, `"recentDatapoints":[95,90,85]`)

	// Re-evaluating with the same data changes nothing.
	res, err = e.EvaluateAlarms()
	require.NoError(t, err)
	assert.Equal(t, 0, res.Transitions)

	// Three minutes later, values are low: back to OK.
	c.t = c.t.Add(3 * time.Minute)
	putMinutes(t, e, c.t, 10, 20, 30)
	require.NoError(t, e.EvaluateAlarm(alarmAccount, "cpu"))
	a, _ = e.GetAlarm(alarmAccount, "cpu")
	assert.Equal(t, cloudwatch.StateOK, a.StateValue)

	items, _, err := e.DescribeAlarmHistory(alarmAccount, cloudwatch.HistoryFilter{AlarmName: "cpu"}, "", 100)
	require.NoError(t, err)
	var types []string
	for _, it := range items {
		types = append(types, it.HistoryItemType)
	}
	// Newest first: OK transition, Action (ALARM), ALARM transition, creation.
	assert.Equal(t, []string{"StateUpdate", "Action", "StateUpdate", "ConfigurationUpdate"}, types)
	assert.Equal(t, "Alarm updated from ALARM to OK", items[0].HistorySummary)
}

func TestAlarmDatapointsToAlarm(t *testing.T) {
	e, c := newAlarmEngine(t)
	a := cpuAlarm("cpu")
	a.DatapointsToAlarm = intp(2)
	_, err := e.PutMetricAlarm(alarmAccount, a)
	require.NoError(t, err)
	putMinutes(t, e, c.t, 90, 10, 95)
	require.NoError(t, e.EvaluateAlarm(alarmAccount, "cpu"))
	got, _ := e.GetAlarm(alarmAccount, "cpu")
	assert.Equal(t, cloudwatch.StateAlarm, got.StateValue)
}

func TestAlarmMissingData(t *testing.T) {
	for treat, want := range map[string]string{
		"":             cloudwatch.StateInsufficientData,
		"missing":      cloudwatch.StateInsufficientData,
		"breaching":    cloudwatch.StateAlarm,
		"notBreaching": cloudwatch.StateOK,
		"ignore":       cloudwatch.StateInsufficientData, // keeps the current state
	} {
		e, _ := newAlarmEngine(t)
		a := cpuAlarm("cpu")
		a.TreatMissingData = treat
		_, err := e.PutMetricAlarm(alarmAccount, a)
		require.NoError(t, err)
		require.NoError(t, e.EvaluateAlarm(alarmAccount, "cpu"))
		got, _ := e.GetAlarm(alarmAccount, "cpu")
		assert.Equal(t, want, got.StateValue, treat)
	}

	// With ignore, an ALARM stays in ALARM when data stops.
	e, c := newAlarmEngine(t)
	a := cpuAlarm("cpu")
	a.TreatMissingData = "ignore"
	_, err := e.PutMetricAlarm(alarmAccount, a)
	require.NoError(t, err)
	putMinutes(t, e, c.t, 90, 90, 90)
	require.NoError(t, e.EvaluateAlarm(alarmAccount, "cpu"))
	c.t = c.t.Add(10 * time.Minute)
	require.NoError(t, e.EvaluateAlarm(alarmAccount, "cpu"))
	got, _ := e.GetAlarm(alarmAccount, "cpu")
	assert.Equal(t, cloudwatch.StateAlarm, got.StateValue)
}

func TestAlarmMetricMath(t *testing.T) {
	e, c := newAlarmEngine(t)
	_, err := e.PutMetricAlarm(alarmAccount, cloudwatch.Alarm{
		Name: "math", EvaluationPeriods: 2, Threshold: f64(100), ComparisonOperator: "GreaterThanOrEqualToThreshold",
		Metrics: []cloudwatch.AlarmQuery{
			{ID: "m1", ReturnData: new(bool), MetricStat: &cloudwatch.AlarmMetricStat{
				Metric: cloudwatch.AlarmMetric{Namespace: "App", MetricName: "CPU", Dimensions: []model.Dimension{{Name: "host", Value: "a"}}},
				Period: 60, Stat: "Maximum"}},
			{ID: "e1", Expression: "m1 * 2", Label: "double"},
		},
	})
	require.NoError(t, err)
	putMinutes(t, e, c.t, 50, 60)
	require.NoError(t, e.EvaluateAlarm(alarmAccount, "math"))
	got, _ := e.GetAlarm(alarmAccount, "math")
	assert.Equal(t, cloudwatch.StateAlarm, got.StateValue)
}

func TestSetAlarmStateActionsAndTags(t *testing.T) {
	e, _ := newAlarmEngine(t)
	_, err := e.PutMetricAlarm(alarmAccount, cpuAlarm("cpu"))
	require.NoError(t, err)

	err = e.SetAlarmState(alarmAccount, "missing", "OK", "test", "")
	assert.Equal(t, cloudwatch.CodeResourceNotFound, apiCode(err))
	err = e.SetAlarmState(alarmAccount, "cpu", "OK", "test", "{bad")
	assert.Equal(t, cloudwatch.CodeInvalidFormat, apiCode(err))
	require.NoError(t, e.SetAlarmState(alarmAccount, "cpu", "ALARM", "manual", `{"k":1}`))
	a, _ := e.GetAlarm(alarmAccount, "cpu")
	assert.Equal(t, "ALARM", a.StateValue)
	assert.Equal(t, "manual", a.StateReason)

	require.NoError(t, e.SetAlarmActionsEnabled(alarmAccount, []string{"cpu", "missing"}, false))
	a, _ = e.GetAlarm(alarmAccount, "cpu")
	assert.False(t, a.ActionsEnabled)

	arn := e.AlarmARN(alarmAccount, "cpu")
	require.NoError(t, e.TagAlarm(arn, []cloudwatch.Tag{{Key: "a", Value: "1"}, {Key: "b", Value: "2"}}))
	require.NoError(t, e.TagAlarm(arn, []cloudwatch.Tag{{Key: "a", Value: "3"}}))
	require.NoError(t, e.UntagAlarm(arn, []string{"b"}))
	tags, err := e.AlarmTags(arn)
	require.NoError(t, err)
	assert.Equal(t, []cloudwatch.Tag{{Key: "a", Value: "3"}}, tags)

	_, err = e.AlarmTags(e.AlarmARN(alarmAccount, "nope"))
	assert.Equal(t, cloudwatch.CodeResourceNotFoundException, apiCode(err))
	_, err = e.AlarmTags("not-an-arn")
	assert.Equal(t, cloudwatch.CodeInvalidParameterValue, apiCode(err))
}
