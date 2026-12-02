package tests

import (
	"encoding/xml"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const alarmARN = "arn:aws:cloudwatch:us-east-1:123456789012:alarm:"

// putAlarmInput is a PutMetricAlarm request with every single-metric member set.
func putAlarmInput(name string) map[string]any {
	return map[string]any{
		"AlarmName":               name,
		"AlarmDescription":        "CPU above 80%",
		"ActionsEnabled":          false,
		"OKActions":               []string{"arn:aws:sns:us-east-1:123456789012:ok"},
		"AlarmActions":            []string{"arn:aws:sns:us-east-1:123456789012:alarm"},
		"InsufficientDataActions": []string{"arn:aws:sns:us-east-1:123456789012:data"},
		"MetricName":              "CPUUtilization",
		"Namespace":               "App",
		"ExtendedStatistic":       "p99",
		"Dimensions": []any{
			map[string]string{"Name": "Service", "Value": "api"},
			map[string]string{"Name": "AZ", "Value": "a"},
		},
		"Period":                           300,
		"Unit":                             "Percent",
		"EvaluationPeriods":                3,
		"DatapointsToAlarm":                2,
		"Threshold":                        80.5,
		"ComparisonOperator":               "GreaterThanOrEqualToThreshold",
		"TreatMissingData":                 "notBreaching",
		"EvaluateLowSampleCountPercentile": "ignore",
		"Tags":                             []any{map[string]string{"Key": "team", "Value": "core"}},
	}
}

// assertAlarmEchoed checks that a DescribeAlarms MetricAlarm echoes putAlarmInput.
func assertAlarmEchoed(t *testing.T, name string, a map[string]any) {
	t.Helper()
	assert.Equal(t, name, a["AlarmName"])
	assert.Equal(t, alarmARN+name, a["AlarmArn"])
	assert.Equal(t, "CPU above 80%", a["AlarmDescription"])
	assert.Equal(t, false, a["ActionsEnabled"])
	assert.Equal(t, []any{"arn:aws:sns:us-east-1:123456789012:ok"}, a["OKActions"])
	assert.Equal(t, []any{"arn:aws:sns:us-east-1:123456789012:alarm"}, a["AlarmActions"])
	assert.Equal(t, []any{"arn:aws:sns:us-east-1:123456789012:data"}, a["InsufficientDataActions"])
	assert.Equal(t, "CPUUtilization", a["MetricName"])
	assert.Equal(t, "App", a["Namespace"])
	assert.Equal(t, "p99", a["ExtendedStatistic"])
	assert.Nil(t, a["Statistic"])
	assert.Equal(t, []any{
		map[string]any{"Name": "Service", "Value": "api"},
		map[string]any{"Name": "AZ", "Value": "a"},
	}, a["Dimensions"])
	assert.EqualValues(t, 300, a["Period"])
	assert.Equal(t, "Percent", a["Unit"])
	assert.EqualValues(t, 3, a["EvaluationPeriods"])
	assert.EqualValues(t, 2, a["DatapointsToAlarm"])
	assert.EqualValues(t, 80.5, a["Threshold"])
	assert.Equal(t, "GreaterThanOrEqualToThreshold", a["ComparisonOperator"])
	assert.Equal(t, "notBreaching", a["TreatMissingData"])
	assert.Equal(t, "ignore", a["EvaluateLowSampleCountPercentile"])
	assert.Equal(t, "INSUFFICIENT_DATA", a["StateValue"])
	assert.Equal(t, "Unchecked: Initial alarm creation", a["StateReason"])
	for _, k := range []string{"StateUpdatedTimestamp", "AlarmConfigurationUpdatedTimestamp", "StateTransitionedTimestamp"} {
		assert.NotNil(t, a[k], k)
	}
}

func TestJSONAlarmLifecycle(t *testing.T) {
	h, _ := newHandler()
	rec, _ := doJSON(t, h, "PutMetricAlarm", putAlarmInput("cpu"))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec, out := doJSON(t, h, "DescribeAlarms", map[string]any{"AlarmNames": []string{"cpu"}, "AlarmTypes": []string{"MetricAlarm"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []any{}, out["CompositeAlarms"])
	alarms := out["MetricAlarms"].([]any)
	require.Len(t, alarms, 1)
	assertAlarmEchoed(t, "cpu", alarms[0].(map[string]any))

	rec, out = doJSON(t, h, "ListTagsForResource", map[string]any{"ResourceARN": alarmARN + "cpu"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []any{map[string]any{"Key": "team", "Value": "core"}}, out["Tags"])

	rec, _ = doJSON(t, h, "TagResource", map[string]any{"ResourceARN": alarmARN + "cpu", "Tags": []any{map[string]string{"Key": "env", "Value": "prod"}}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec, _ = doJSON(t, h, "UntagResource", map[string]any{"ResourceARN": alarmARN + "cpu", "TagKeys": []string{"team"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	_, out = doJSON(t, h, "ListTagsForResource", map[string]any{"ResourceARN": alarmARN + "cpu"})
	assert.Equal(t, []any{map[string]any{"Key": "env", "Value": "prod"}}, out["Tags"])

	rec, _ = doJSON(t, h, "SetAlarmState", map[string]any{"AlarmName": "cpu", "StateValue": "ALARM", "StateReason": "testing"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	_, out = doJSON(t, h, "DescribeAlarms", map[string]any{"StateValue": "ALARM"})
	require.Len(t, out["MetricAlarms"], 1)

	rec, out = doJSON(t, h, "DescribeAlarmHistory", map[string]any{"AlarmName": "cpu", "HistoryItemType": "StateUpdate"})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	items := out["AlarmHistoryItems"].([]any)
	require.Len(t, items, 1)
	assert.Equal(t, "Alarm updated from INSUFFICIENT_DATA to ALARM", items[0].(map[string]any)["HistorySummary"])

	_, out = doJSON(t, h, "DescribeAlarmsForMetric", map[string]any{"Namespace": "App", "MetricName": "CPUUtilization"})
	require.Len(t, out["MetricAlarms"], 1)

	rec, _ = doJSON(t, h, "EnableAlarmActions", map[string]any{"AlarmNames": []string{"cpu"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	_, out = doJSON(t, h, "DescribeAlarms", map[string]any{"AlarmNamePrefix": "cp"})
	assert.Equal(t, true, out["MetricAlarms"].([]any)[0].(map[string]any)["ActionsEnabled"])

	rec, _ = doJSON(t, h, "DeleteAlarms", map[string]any{"AlarmNames": []string{"cpu"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	_, out = doJSON(t, h, "DescribeAlarms", map[string]any{"AlarmNames": []string{"cpu"}})
	assert.Equal(t, []any{}, out["MetricAlarms"])
}

func TestAlarmErrors(t *testing.T) {
	h, _ := newHandler()
	rec, out := doJSON(t, h, "DeleteAlarms", map[string]any{"AlarmNames": []string{"missing"}})
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "ResourceNotFound", out["__type"])
	assert.Equal(t, "ResourceNotFound;Sender", rec.Header().Get("X-Amzn-Query-Error"))

	rec, out = doJSON(t, h, "ListTagsForResource", map[string]any{"ResourceARN": alarmARN + "missing"})
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "ResourceNotFoundException", out["__type"])

	in := putAlarmInput("x")
	in["Statistic"] = "Average"
	rec, out = doCBOR(t, h, "PutMetricAlarm", in)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "com.amazonaws.cloudwatch#InvalidParameterCombinationException", out["__type"])

	in = putAlarmInput("x")
	delete(in, "EvaluationPeriods")
	rec, out = doJSON(t, h, "PutMetricAlarm", in)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Equal(t, "MissingRequiredParameterException", out["__type"])

	in = putAlarmInput("x")
	in["Period"] = 7
	rec = doQuery(h, url.Values{"Action": {"PutMetricAlarm"}, "Version": {"2010-08-01"}, "AlarmName": {"x"}, "MetricName": {"m"},
		"Namespace": {"App"}, "Statistic": {"Sum"}, "Period": {"7"}, "EvaluationPeriods": {"1"}, "Threshold": {"1"},
		"ComparisonOperator": {"GreaterThanThreshold"}})
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "<Code>ValidationError</Code>")

	rec, out = doJSON(t, h, "SetAlarmState", map[string]any{"AlarmName": "missing", "StateValue": "OK", "StateReason": "r"})
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Equal(t, "ResourceNotFound", out["__type"])
}

func TestCBORMetricMathAlarmRoundTrip(t *testing.T) {
	h, _ := newHandler()
	rec, _ := doCBOR(t, h, "PutMetricAlarm", map[string]any{
		"AlarmName": "errors-rate", "EvaluationPeriods": 2, "Threshold": 5.0, "ComparisonOperator": "GreaterThanThreshold",
		"TreatMissingData": "missing",
		"Metrics": []any{
			map[string]any{"Id": "e1", "Expression": "100 * errors / requests", "Label": "Error rate", "ReturnData": true},
			map[string]any{"Id": "errors", "ReturnData": false, "MetricStat": map[string]any{
				"Metric": map[string]any{"Namespace": "App", "MetricName": "Errors", "Dimensions": []any{map[string]any{"Name": "Service", "Value": "api"}}},
				"Period": 60, "Stat": "Sum", "Unit": "Count"}},
			map[string]any{"Id": "requests", "ReturnData": false, "MetricStat": map[string]any{
				"Metric": map[string]any{"Namespace": "App", "MetricName": "Requests"}, "Period": 60, "Stat": "Sum"}},
		},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	rec, out := doCBOR(t, h, "DescribeAlarms", map[string]any{"AlarmNames": []string{"errors-rate"}})
	require.Equal(t, http.StatusOK, rec.Code)
	alarms := out["MetricAlarms"].([]any)
	require.Len(t, alarms, 1)
	a := alarms[0].(map[string]any)
	assert.Nil(t, a["MetricName"])
	assert.Nil(t, a["Period"])
	metrics := a["Metrics"].([]any)
	require.Len(t, metrics, 3)
	e1 := metrics[0].(map[string]any)
	assert.Equal(t, "100 * errors / requests", e1["Expression"])
	assert.Equal(t, "Error rate", e1["Label"])
	assert.Equal(t, true, e1["ReturnData"])
	errs := metrics[1].(map[string]any)
	assert.Equal(t, false, errs["ReturnData"])
	ms := errs["MetricStat"].(map[string]any)
	assert.EqualValues(t, 60, ms["Period"])
	assert.Equal(t, "Sum", ms["Stat"])
	assert.Equal(t, "Count", ms["Unit"])
	assert.Equal(t, []any{map[string]any{"Name": "Service", "Value": "api"}}, ms["Metric"].(map[string]any)["Dimensions"])
}

func TestQueryAlarmRoundTrip(t *testing.T) {
	h, _ := newHandler()
	rec := doQuery(h, url.Values{
		"Action": {"PutMetricAlarm"}, "Version": {"2010-08-01"}, "AlarmName": {"q-alarm"}, "AlarmDescription": {"desc"},
		"ActionsEnabled": {"true"}, "AlarmActions.member.1": {"arn:aws:sns:us-east-1:123456789012:a"},
		"MetricName": {"Latency"}, "Namespace": {"App"}, "Statistic": {"Average"}, "Period": {"60"},
		"Dimensions.member.1.Name": {"Service"}, "Dimensions.member.1.Value": {"api"},
		"EvaluationPeriods": {"2"}, "Threshold": {"250"}, "ComparisonOperator": {"LessThanThreshold"}, "Unit": {"Milliseconds"},
		"Tags.member.1.Key": {"k"}, "Tags.member.1.Value": {"v"},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "<PutMetricAlarmResponse")

	rec = doQuery(h, url.Values{"Action": {"DescribeAlarms"}, "Version": {"2010-08-01"}, "AlarmNames.member.1": {"q-alarm"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var da struct {
		Result struct {
			MetricAlarms []struct {
				AlarmName          string   `xml:"AlarmName"`
				AlarmArn           string   `xml:"AlarmArn"`
				AlarmDescription   string   `xml:"AlarmDescription"`
				ActionsEnabled     bool     `xml:"ActionsEnabled"`
				AlarmActions       []string `xml:"AlarmActions>member"`
				MetricName         string   `xml:"MetricName"`
				Statistic          string   `xml:"Statistic"`
				Period             int      `xml:"Period"`
				EvaluationPeriods  int      `xml:"EvaluationPeriods"`
				Threshold          float64  `xml:"Threshold"`
				ComparisonOperator string   `xml:"ComparisonOperator"`
				Unit               string   `xml:"Unit"`
				StateValue         string   `xml:"StateValue"`
				StateUpdated       string   `xml:"StateUpdatedTimestamp"`
				Dimensions         []struct {
					Name  string `xml:"Name"`
					Value string `xml:"Value"`
				} `xml:"Dimensions>member"`
			} `xml:"MetricAlarms>member"`
		} `xml:"DescribeAlarmsResult"`
	}
	require.NoError(t, xml.Unmarshal(rec.Body.Bytes(), &da))
	require.Len(t, da.Result.MetricAlarms, 1)
	a := da.Result.MetricAlarms[0]
	assert.Equal(t, "q-alarm", a.AlarmName)
	assert.Equal(t, alarmARN+"q-alarm", a.AlarmArn)
	assert.Equal(t, "desc", a.AlarmDescription)
	assert.True(t, a.ActionsEnabled)
	assert.Equal(t, []string{"arn:aws:sns:us-east-1:123456789012:a"}, a.AlarmActions)
	assert.Equal(t, "Average", a.Statistic)
	assert.Equal(t, 60, a.Period)
	assert.Equal(t, 2, a.EvaluationPeriods)
	assert.Equal(t, 250.0, a.Threshold)
	assert.Equal(t, "LessThanThreshold", a.ComparisonOperator)
	assert.Equal(t, "Milliseconds", a.Unit)
	assert.Equal(t, "INSUFFICIENT_DATA", a.StateValue)
	assert.NotEmpty(t, a.StateUpdated)
	require.Len(t, a.Dimensions, 1)
	assert.Equal(t, "api", a.Dimensions[0].Value)

	rec = doQuery(h, url.Values{"Action": {"ListTagsForResource"}, "Version": {"2010-08-01"}, "ResourceARN": {alarmARN + "q-alarm"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "<Tags><member><Key>k</Key><Value>v</Value></member></Tags>")

	rec = doQuery(h, url.Values{"Action": {"DeleteAlarms"}, "Version": {"2010-08-01"}, "AlarmNames.member.1": {"q-alarm"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "<DeleteAlarmsResponse")
}
