package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
)

func testEngine() *cloudwatch.Engine {
	return cloudwatch.New(memory.New(), cloudwatch.Options{Region: "eu-west-1"})
}

func TestCloudwatchResourceMapperAlarmARNs(t *testing.T) {
	e := testEngine()
	th := 1.0
	_, err := e.PutMetricAlarm("123456789012", cloudwatch.Alarm{Name: "tagged", Namespace: "App", MetricName: "m", Statistic: "Average",
		Period: 60, EvaluationPeriods: 1, Threshold: &th, ComparisonOperator: "GreaterThanThreshold", Tags: []cloudwatch.Tag{{Key: "team", Value: "core"}}})
	require.NoError(t, err)
	mapper := cloudwatchResourceMapper(e, "123456789012")
	arn := "arn:aws:cloudwatch:eu-west-1:123456789012:alarm:"
	for name, tc := range map[string]struct {
		action, body string
		want         []string
	}{
		"put":              {"PutMetricAlarm", `{"AlarmName":"cpu","Tags":[{"Key":"env","Value":"prod"}]}`, []string{arn + "cpu"}},
		"delete":           {"DeleteAlarms", `{"AlarmNames":["a","b"]}`, []string{arn + "a", arn + "b"}},
		"list":             {"DescribeAlarms", `{}`, []string{arn + "*"}},
		"tags":             {"ListTagsForResource", `{"ResourceARN":"` + arn + `tagged"}`, []string{arn + "tagged"}},
		"untag":            {"UntagResource", `{"ResourceARN":"` + arn + `tagged","TagKeys":["team"]}`, []string{arn + "tagged"}},
		"metrics":          {"ListMetrics", `{"Namespace":"App"}`, nil},
		"dashboard put":    {"PutDashboard", `{"DashboardName":"ops","DashboardBody":"{}"}`, []string{"arn:aws:cloudwatch::123456789012:dashboard/ops"}},
		"dashboard get":    {"GetDashboard", `{"DashboardName":"ops"}`, []string{"arn:aws:cloudwatch::123456789012:dashboard/ops"}},
		"dashboard delete": {"DeleteDashboards", `{"DashboardNames":["a","b"]}`, []string{"arn:aws:cloudwatch::123456789012:dashboard/a", "arn:aws:cloudwatch::123456789012:dashboard/b"}},
		"dashboard list":   {"ListDashboards", `{"DashboardNamePrefix":"team-"}`, []string{"arn:aws:cloudwatch::123456789012:dashboard/team-*"}},
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/x-amz-json-1.0")
		r.Header.Set("X-Amz-Target", "GraniteServiceVersion20100801."+tc.action)
		target, err := mapper(r, []byte(tc.body))
		require.NoError(t, err, name)
		var got []string
		for _, res := range target.Resources {
			got = append(got, res.ARN)
		}
		assert.Equal(t, tc.want, got, name)
		switch name {
		case "put":
			assert.Equal(t, []string{"prod"}, target.Context.Get("aws:RequestTag/env"))
		case "tags":
			assert.Equal(t, map[string]string{"team": "core"}, target.Resources[0].Tags)
		case "untag":
			assert.Equal(t, []string{"team"}, target.Context.Get("aws:TagKeys"))
		}
	}
}

func TestCloudwatchResourceMapperSetsNamespace(t *testing.T) {
	for name, tc := range map[string]struct{ contentType, target, body string }{
		"query": {"application/x-www-form-urlencoded", "", "Action=PutMetricData&Version=2010-08-01&Namespace=App&MetricData.member.1.MetricName=m"},
		"json":  {"application/x-amz-json-1.0", "GraniteServiceVersion20100801.PutMetricData", `{"Namespace":"App","MetricData":[{"MetricName":"m"}]}`},
	} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", tc.contentType)
		if tc.target != "" {
			r.Header.Set("X-Amz-Target", tc.target)
		}
		target, err := cloudwatchResourceMapper(testEngine(), "123456789012")(r, []byte(tc.body))
		require.NoError(t, err, name)
		require.NotNil(t, target, name)
		assert.Equal(t, "PutMetricData", target.Action, name)
		assert.Equal(t, []string{"App"}, target.Context.Get("cloudwatch:namespace"), name)
		assert.Empty(t, target.Resources, name)
	}
}
