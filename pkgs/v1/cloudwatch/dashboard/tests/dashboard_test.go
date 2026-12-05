package tests

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/dashboard"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/dashboard/builtin"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/metricmath"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
)

const acct = "123456789012"

func TestRowsExpandShorthand(t *testing.T) {
	props, err := dashboard.ParseMetricProps(json.RawMessage(`{"metrics":[
		["App","CPU","host","a",{"stat":"p99","id":"m1"}],
		["...","b"],
		[".","Mem",".","c"],
		[{"expression":"m1 * 2","label":"double"}]]}`))
	require.NoError(t, err)
	rows, err := props.Rows()
	require.NoError(t, err)
	require.Len(t, rows, 4)
	assert.Equal(t, "p99", rows[0].Options.Stat)
	assert.Equal(t, [][2]string{{"host", "a"}}, rows[0].Dimensions)
	assert.Equal(t, "CPU", rows[1].MetricName)
	assert.Equal(t, [][2]string{{"host", "a"}, {"b", ""}}[0:1], rows[1].Dimensions[:1])
	assert.Equal(t, "Mem", rows[2].MetricName)
	assert.Equal(t, [][2]string{{"host", "c"}}, rows[2].Dimensions)
	assert.True(t, rows[3].IsExpression())
}

func TestApplyVariables(t *testing.T) {
	body := []byte(`{"variables":[
		{"type":"property","property":"host","id":"host","defaultValue":"a"},
		{"type":"pattern","pattern":"\\$job","id":"job","defaultValue":"node"}],
	 "widgets":[{"type":"metric","properties":{"region":"r","metrics":[
		["App","CPU","host","x"],["...","Mem","host","y"],
		[{"expression":"up{job=\"$job\"}","queryLanguage":"PromQL"}]]}}]}`)
	out, err := dashboard.ApplyVariables(body, map[string]string{"host": "web-1"})
	require.NoError(t, err)
	b, err := dashboard.Parse(out)
	require.NoError(t, err)
	props, err := dashboard.ParseMetricProps(b.Widgets[0].Properties)
	require.NoError(t, err)
	rows, err := props.Rows()
	require.NoError(t, err)
	assert.Equal(t, "web-1", rows[0].Dimensions[0][1])
	assert.Equal(t, "web-1", rows[1].Dimensions[0][1])
	assert.Equal(t, `up{job="node"}`, rows[2].Options.Expression)
}

func TestParseTime(t *testing.T) {
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	for in, want := range map[string]time.Time{
		"-PT3H":                now.Add(-3 * time.Hour),
		"-P1D":                 now.Add(-24 * time.Hour),
		"-PT15M":               now.Add(-15 * time.Minute),
		"-P1W":                 now.Add(-7 * 24 * time.Hour),
		"2026-01-01T10:00:00Z": time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC),
	} {
		got, err := dashboard.ParseTime(in, now)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	_, err := dashboard.ParseTime("yesterday", now)
	assert.Error(t, err)
}

func TestTerraformExport(t *testing.T) {
	hcl, err := dashboard.Terraform("my-dash", []byte(`{"widgets":[{"type":"metric","x":0,"properties":{"region":"us-east-1","metrics":[["App","CPU",{"stat":"p99"}],[{"expression":"rate(x[5m])","queryLanguage":"PromQL"}]],"title":"cost ${var}"}}]}`))
	require.NoError(t, err)
	assert.Contains(t, hcl, `resource "aws_cloudwatch_dashboard" "my-dash" {`)
	assert.Contains(t, hcl, `dashboard_name = "my-dash"`)
	assert.Contains(t, hcl, `dashboard_body = jsonencode({`)
	assert.Contains(t, hcl, `["App", "CPU", { stat = "p99" }]`)
	assert.Contains(t, hcl, `queryLanguage = "PromQL"`)
	assert.Contains(t, hcl, `"cost $${var}"`, "template sequences are escaped")
}

func TestBuiltinDashboardsAreValid(t *testing.T) {
	require.Len(t, builtin.All(), 4)
	for _, d := range builtin.All() {
		assert.Empty(t, cloudwatch.ValidateDashboardBody(d.Body), d.Name)
		assert.True(t, cloudwatch.ValidDashboardName(d.Name), d.Name)
	}
}

// One widget mixing every language: a CloudWatch metric, PromQL (injected),
// Metrics Insights SQL and metric math over the PromQL result.
func TestEvaluatorMixesLanguages(t *testing.T) {
	e := cloudwatch.New(memory.New(), cloudwatch.Options{})
	now := time.Now().Truncate(time.Minute)
	var data []model.Datum
	for _, host := range []string{"a", "b"} {
		m := model.NewMetricID("App", "CPU", []model.Dimension{{Name: "host", Value: host}})
		for i := 1; i <= 3; i++ {
			ts := now.Add(-time.Duration(i) * time.Minute)
			data = append(data, model.Datum{Metric: m, Timestamp: ts, Agg: model.WeightedValues([]float64{10, 30}, nil, ts)})
		}
	}
	_, err := e.Put(context.Background(), acct, data)
	require.NoError(t, err)
	var promCalls int
	ev := &dashboard.Evaluator{Engine: e, PromQL: func(_ context.Context, account, q string, start, end time.Time, step time.Duration) ([]metricmath.Series, error) {
		promCalls++
		assert.Equal(t, acct, account)
		return []metricmath.Series{{Label: `up{job="x"}`, Times: []int64{start.Unix()}, Values: []float64{1}}}, nil
	}}
	props, err := dashboard.ParseMetricProps(json.RawMessage(`{"view":"heatmap","period":60,"metrics":[
		["App","CPU","host","a",{"stat":"p99","label":"p99 a"}],
		[{"expression":"up","queryLanguage":"PromQL","id":"p"}],
		[{"expression":"SELECT MAX(CPU) FROM SCHEMA(App, host) GROUP BY host"}],
		[{"expression":"p * 100","label":"pct"}]]}`))
	require.NoError(t, err)
	res, err := ev.Metric(context.Background(), acct, props, dashboard.Range{Start: now.Add(-10 * time.Minute), End: now, PeriodOverride: "inherit"})
	require.NoError(t, err)
	assert.Equal(t, 1, promCalls)
	langs := map[string][]string{}
	for _, s := range res.Series {
		langs[s.Language] = append(langs[s.Language], s.Label)
	}
	assert.Equal(t, []string{"p99 a"}, langs["metric"])
	assert.Equal(t, []string{`up{job="x"}`}, langs["promql"])
	assert.Equal(t, []string{"a", "b"}, langs["sql"])
	assert.Equal(t, []string{"pct"}, langs["math"])
	assert.Equal(t, 60, res.Period)
	require.NotEmpty(t, res.Heatmap)
	assert.Len(t, res.Heatmap[0].Deciles, 11)
	assert.Equal(t, 10.0, res.Heatmap[0].Deciles[0])
	assert.Equal(t, 30.0, res.Heatmap[0].Deciles[10])
}
