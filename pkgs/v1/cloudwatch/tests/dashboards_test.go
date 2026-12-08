package tests

import (
	"context"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
)

const acct = "123456789012"

func TestDashboardCRUDIsPerAccountAndByteForByte(t *testing.T) {
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			e := cloudwatch.New(st, cloudwatch.Options{})
			body := []byte(`{ "widgets" : [ ], "start":"-PT6H" }`)
			created, err := e.PutDashboard(acct, "ops", body, "alice")
			require.NoError(t, err)
			assert.True(t, created)
			created, err = e.PutDashboard(acct, "ops", body, "bob")
			require.NoError(t, err)
			assert.False(t, created)

			d, err := e.GetDashboard(acct, "ops")
			require.NoError(t, err)
			assert.Equal(t, body, d.Body)
			assert.Equal(t, "alice", d.CreatedBy)
			assert.Equal(t, "bob", d.ModifiedBy)

			_, err = e.GetDashboard("210987654321", "ops")
			var ae *cloudwatch.APIError
			require.ErrorAs(t, err, &ae)
			assert.Equal(t, cloudwatch.CodeResourceNotFound, ae.Code)
		})
	}
}

func TestListDashboardsPrefixAndPagination(t *testing.T) {
	e := cloudwatch.New(memory.New(), cloudwatch.Options{})
	for i := 0; i < 5; i++ {
		_, err := e.PutDashboard(acct, fmt.Sprintf("team-%d", i), []byte(`{"widgets":[]}`), "")
		require.NoError(t, err)
	}
	_, err := e.PutDashboard(acct, "other", []byte(`{"widgets":[]}`), "")
	require.NoError(t, err)
	page, next, err := e.ListDashboards(acct, "team-", "", 2)
	require.NoError(t, err)
	require.Len(t, page, 2)
	assert.Equal(t, "team-0", page[0].Name)
	assert.NotEmpty(t, next)
	var names []string
	for token := ""; ; {
		page, next, err = e.ListDashboards(acct, "team-", token, 2)
		require.NoError(t, err)
		for _, d := range page {
			names = append(names, d.Name)
		}
		if next == "" {
			break
		}
		token = next
	}
	assert.Equal(t, []string{"team-0", "team-1", "team-2", "team-3", "team-4"}, names)
}

func TestValidateDashboardBody(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want []string // data paths
	}{
		"valid":              {`{"widgets":[{"type":"text","x":0,"y":0,"width":24,"height":2,"properties":{"markdown":"x"}}],"periodOverride":"auto"}`, nil},
		"extension kept":     {`{"widgets":[{"type":"metric","properties":{"region":"us-east-1","view":"heatmap","metrics":[[{"expression":"up","queryLanguage":"PromQL","custom":1}]]}}]}`, nil},
		"not json":           {`{`, []string{""}},
		"no widgets":         {`{}`, []string{""}},
		"bad type":           {`{"widgets":[{"type":"chart","properties":{}}]}`, []string{"/widgets/0/type"}},
		"outside grid":       {`{"widgets":[{"type":"text","x":20,"width":6,"properties":{"markdown":""}}]}`, []string{"/widgets/0"}},
		"width too big":      {`{"widgets":[{"type":"text","width":25,"properties":{"markdown":""}}]}`, []string{"/widgets/0/width"}},
		"metric no region":   {`{"widgets":[{"type":"metric","properties":{"metrics":[["A","B"]]}}]}`, []string{"/widgets/0/properties"}},
		"bad view":           {`{"widgets":[{"type":"metric","properties":{"region":"r","view":"line","metrics":[]}}]}`, []string{"/widgets/0/properties/view"}},
		"options not last":   {`{"widgets":[{"type":"metric","properties":{"region":"r","metrics":[["A",{"stat":"Sum"},"B"]]}}]}`, []string{"/widgets/0/properties/metrics/0/1", "/widgets/0/properties/metrics/0/2"}},
		"bad periodOverride": {`{"widgets":[],"periodOverride":"never"}`, []string{"/periodOverride"}},
		"bad variable":       {`{"widgets":[],"variables":[{"type":"property","id":"h"}]}`, []string{"/variables/0"}},
	} {
		msgs := cloudwatch.ValidateDashboardBody([]byte(tc.body))
		var paths []string
		for _, m := range msgs {
			paths = append(paths, m.DataPath)
		}
		assert.Equal(t, tc.want, paths, name)
	}
}

func TestGetMetricDataMetricsInsights(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	e := cloudwatch.New(memory.New(), cloudwatch.Options{Now: func() time.Time { return now }})
	var data []model.Datum
	for i, host := range []string{"a", "b", "c"} {
		for m := 0; m < 3; m++ {
			ts := now.Add(-time.Duration(m+1) * time.Minute)
			data = append(data, model.Datum{Metric: cpu(host), Timestamp: ts, Agg: model.SingleValue(float64(10*(i+1)), ts)})
		}
	}
	other := model.NewMetricID("App", "CPU", []model.Dimension{{Name: "host", Value: "d"}, {Name: "az", Value: "1a"}})
	data = append(data, model.Datum{Metric: other, Timestamp: now.Add(-time.Minute), Agg: model.SingleValue(100, now.Add(-time.Minute))})
	_, err := e.Put(context.Background(), acct, data)
	require.NoError(t, err)

	run := func(expr string, extra ...cloudwatch.DataQuery) []cloudwatch.DataResult {
		qs := append([]cloudwatch.DataQuery{{ID: "q", Expression: expr, Period: time.Minute, ReturnData: true}}, extra...)
		res, err := e.GetMetricData(acct, qs, now.Add(-5*time.Minute), now, true)
		require.NoError(t, err, expr)
		return res
	}

	// FROM namespace: every CPU series, one aggregated series.
	res := run(`SELECT MAX(CPU) FROM App`)
	require.Len(t, res, 1)
	assert.Equal(t, 100.0, res[0].Values[len(res[0].Values)-1])

	// SCHEMA: only series with exactly the host dimension; AVG of all observations.
	res = run(`SELECT AVG(CPU) FROM SCHEMA(App, host)`)
	require.Len(t, res, 1)
	assert.Equal(t, []float64{20, 20, 20}, res[0].Values)

	// GROUP BY + ORDER BY + LIMIT: top 2.
	res = run(`select avg(CPU) from SCHEMA("App", host) group by host order by max() desc limit 2`)
	require.Len(t, res, 2)
	assert.Equal(t, "c", res[0].Label)
	assert.Equal(t, "b", res[1].Label)

	// WHERE.
	res = run(`SELECT SUM(CPU) FROM App WHERE host != 'a' AND host != 'd'`)
	require.Len(t, res, 1)
	assert.Equal(t, []float64{50, 50, 50}, res[0].Values)

	// Metric math over a grouped query (an array) and a single one.
	res, err = e.GetMetricData(acct, []cloudwatch.DataQuery{
		{ID: "g", Expression: `SELECT AVG(CPU) FROM SCHEMA(App, host) GROUP BY host`, Period: time.Minute},
		{ID: "total", Expression: `SUM(g)`, Period: time.Minute, ReturnData: true},
	}, now.Add(-5*time.Minute), now, true)
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, []float64{60, 60, 60}, res[0].Values)

	_, err = e.GetMetricData(acct, []cloudwatch.DataQuery{{ID: "q", Expression: "SELECT AVG(CPU)", ReturnData: true}}, now.Add(-time.Hour), now, true)
	var ve *cloudwatch.ValidationError
	require.ErrorAs(t, err, &ve)
	assert.Contains(t, ve.Msg, "Metrics Insights")
}

func TestDashboardShareLinks(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	c := &clock{t: now}
	e := cloudwatch.New(memory.New(), cloudwatch.Options{Now: c.now})
	_, err := e.PutDashboard(acct, "ops", []byte(`{"widgets":[]}`), "")
	require.NoError(t, err)

	sh, token, err := e.CreateDashboardShare(acct, "ops", "alice", now.Add(time.Hour), "-PT1H", "")
	require.NoError(t, err)
	assert.NotEmpty(t, token)
	assert.NotContains(t, sh.ID, token)

	got, err := e.ResolveDashboardShare(token)
	require.NoError(t, err)
	assert.Equal(t, "ops", got.Dashboard)
	assert.EqualValues(t, 1, got.Accesses)

	_, err = e.ResolveDashboardShare("wrong")
	assert.ErrorIs(t, err, cloudwatch.ErrShareNotFound)

	c.t = now.Add(2 * time.Hour)
	_, err = e.ResolveDashboardShare(token)
	assert.ErrorIs(t, err, cloudwatch.ErrShareNotFound, "expired")

	c.t = now
	_, token2, err := e.CreateDashboardShare(acct, "ops", "", time.Time{}, "", "")
	require.NoError(t, err)
	list, err := e.DashboardShares(acct, "ops")
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.NoError(t, e.DeleteDashboards(acct, []string{"ops"}))
	_, err = e.ResolveDashboardShare(token2)
	assert.ErrorIs(t, err, cloudwatch.ErrShareNotFound, "links die with their dashboard")
}

// TestListDashboardsPagesByName walks every page of the dashboards of an
// account and checks that the pages join up in name order without gaps or
// repeats, and that an offset token issued before name cursors still
// selects a page.
func TestListDashboardsPagesByName(t *testing.T) {
	e := cloudwatch.New(memory.New(), cloudwatch.Options{})
	const total = 19
	for i := 0; i < total; i++ {
		_, err := e.PutDashboard(acct, fmt.Sprintf("dash-%02d", i), []byte(`{"widgets":[]}`), "")
		require.NoError(t, err)
	}
	_, err := e.PutDashboard("210987654321", "dash-00", []byte(`{"widgets":[]}`), "")
	require.NoError(t, err)

	var names []string
	pages := 0
	for token := ""; ; {
		page, next, err := e.ListDashboards(acct, "", token, 4)
		require.NoError(t, err)
		require.NotEmpty(t, page, "page %d is empty while a next token was issued", pages)
		for _, d := range page {
			names = append(names, d.Name)
		}
		pages++
		if next == "" {
			break
		}
		token = next
	}
	assert.Equal(t, 5, pages)
	require.Len(t, names, total, "dashboards of other accounts are not listed")
	for i, name := range names {
		assert.Equal(t, fmt.Sprintf("dash-%02d", i), name, "dashboards are listed in name order")
	}

	// An offset token issued before name cursors still selects a page.
	page, _, err := e.ListDashboards(acct, "", base64.RawURLEncoding.EncodeToString([]byte("7")), 3)
	require.NoError(t, err)
	require.Len(t, page, 3)
	assert.Equal(t, "dash-07", page[0].Name)
}
