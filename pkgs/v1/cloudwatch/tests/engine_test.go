package tests

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv"
	"github.com/tguidoux/openaws/pkgs/v1/common/kv/memory"
	kvsqlite "github.com/tguidoux/openaws/pkgs/v1/common/kv/sqlite"

	_ "modernc.org/sqlite"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func stores(t *testing.T) map[string]kv.Store {
	sq, db, err := kvsqlite.Open(filepath.Join(t.TempDir(), "cw.db"))
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	return map[string]kv.Store{"memory": memory.New(), "sqlite": sq}
}

func cpu(host string) model.MetricID {
	return model.NewMetricID("App", "CPU", []model.Dimension{{Name: "host", Value: host}})
}

func TestPutAndQueryPeriods(t *testing.T) {
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
			c := &clock{now}
			e := cloudwatch.New(st, cloudwatch.Options{Now: c.now})
			var data []model.Datum
			for i := 0; i < 120; i++ {
				ts := now.Add(-2*time.Minute + time.Duration(i)*time.Second)
				data = append(data, model.Datum{Metric: cpu("a"), Timestamp: ts, Unit: "Percent", Agg: model.SingleValue(float64(i), ts)})
			}
			res, err := e.Put(context.Background(), "111", data)
			require.NoError(t, err)
			assert.Equal(t, 120, res.Accepted)

			s, err := e.GetSeries("111", cpu("a"))
			require.NoError(t, err)
			assert.Equal(t, "Percent", s.Unit)

			buckets, err := e.Query("111", s.ID, now.Add(-2*time.Minute), now, time.Minute)
			require.NoError(t, err)
			require.Len(t, buckets, 2)
			assert.Equal(t, 60.0, buckets[0].Agg.Count)
			assert.Equal(t, 0.0, buckets[0].Agg.Min)
			assert.Equal(t, 59.0, buckets[0].Agg.Max)
			assert.Equal(t, 119.0, buckets[1].Agg.Max)

			// 10-second periods come from the raw tier.
			fine, err := e.Query("111", s.ID, now.Add(-time.Minute), now, 10*time.Second)
			require.NoError(t, err)
			assert.Len(t, fine, 6)

			// Another account sees nothing.
			_, err = e.GetSeries("222", cpu("a"))
			assert.ErrorIs(t, err, kv.ErrNotFound)
		})
	}
}

func TestOldDataUsesRollupsAndRetention(t *testing.T) {
	st := memory.New()
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	c := &clock{now}
	e := cloudwatch.New(st, cloudwatch.Options{Now: c.now})
	old := now.Add(-48 * time.Hour)
	_, err := e.Put(context.Background(), "1", []model.Datum{
		{Metric: cpu("a"), Timestamp: old, Agg: model.SingleValue(5, old)},
		{Metric: cpu("a"), Timestamp: old.Add(10 * time.Second), Agg: model.SingleValue(7, old)},
	})
	require.NoError(t, err)
	s, _ := e.GetSeries("1", cpu("a"))
	// Raw tier does not keep 48h old data, so the 1-minute rollup answers.
	b, err := e.Query("1", s.ID, old.Add(-time.Hour), old.Add(time.Hour), time.Minute)
	require.NoError(t, err)
	require.Len(t, b, 1)
	assert.Equal(t, 2.0, b[0].Agg.Count)

	// 70 days later every tier dropped it: Compact removes the series.
	c.t = now.Add(70 * 24 * time.Hour)
	_, removed, err := e.Compact()
	require.NoError(t, err)
	assert.Equal(t, 1, removed)
	all, _ := e.AllSeries("1")
	assert.Empty(t, all)
}

func TestCompactDropsExpiredChunks(t *testing.T) {
	st := memory.New()
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	c := &clock{now}
	e := cloudwatch.New(st, cloudwatch.Options{Now: c.now})
	_, err := e.Put(context.Background(), "1", []model.Datum{{Metric: cpu("a"), Timestamp: now, Agg: model.SingleValue(1, now)}})
	require.NoError(t, err)
	c.t = now.Add(2 * 24 * time.Hour)
	_, err = e.Put(context.Background(), "1", []model.Datum{{Metric: cpu("a"), Timestamp: c.t, Agg: model.SingleValue(1, c.t)}})
	require.NoError(t, err)
	chunks, removed, err := e.Compact()
	require.NoError(t, err)
	assert.Equal(t, 0, removed)
	assert.Equal(t, 1, chunks) // the raw chunk of day 0
	// Running again is a no-op.
	chunks, _, err = e.Compact()
	require.NoError(t, err)
	assert.Equal(t, 0, chunks)
}

func TestListMetricsFiltersAndPaginates(t *testing.T) {
	e := cloudwatch.New(memory.New(), cloudwatch.Options{})
	now := time.Now()
	var data []model.Datum
	for _, h := range []string{"a", "b", "c"} {
		data = append(data, model.Datum{Metric: cpu(h), Timestamp: now, Agg: model.SingleValue(1, now)})
	}
	data = append(data, model.Datum{Metric: model.NewMetricID("Other", "Mem", nil), Timestamp: now, Agg: model.SingleValue(1, now)})
	_, err := e.Put(context.Background(), "1", data)
	require.NoError(t, err)

	page, err := e.ListMetrics("1", cloudwatch.ListFilter{Namespace: "App"}, "", 2)
	require.NoError(t, err)
	assert.Len(t, page.Series, 2)
	require.NotEmpty(t, page.NextToken)
	page2, err := e.ListMetrics("1", cloudwatch.ListFilter{Namespace: "App"}, page.NextToken, 2)
	require.NoError(t, err)
	assert.Len(t, page2.Series, 1)
	assert.Empty(t, page2.NextToken)

	b := "b"
	page, err = e.ListMetrics("1", cloudwatch.ListFilter{Dimensions: []cloudwatch.DimensionFilter{{Name: "host", Value: &b}}}, "", 0)
	require.NoError(t, err)
	require.Len(t, page.Series, 1)
	assert.Equal(t, cpu("b").Hash(), page.Series[0].ID)

	ns, err := e.Namespaces("1")
	require.NoError(t, err)
	assert.Equal(t, map[string]int{"App": 3, "Other": 1}, ns)
}

func TestPutDropsOutOfRange(t *testing.T) {
	e := cloudwatch.New(memory.New(), cloudwatch.Options{})
	old := time.Now().Add(-100 * 24 * time.Hour)
	res, err := e.Put(context.Background(), "1", []model.Datum{{Metric: cpu("a"), Timestamp: old, Agg: model.SingleValue(1, old)}})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Dropped)
	_, err = e.Put(context.Background(), "", nil)
	assert.ErrorIs(t, err, cloudwatch.ErrInvalidAccount)
}

func TestGetMetricDataAndStatistics(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	c := &clock{now}
	e := cloudwatch.New(memory.New(), cloudwatch.Options{Now: c.now})
	var data []model.Datum
	for i := 0; i < 10; i++ {
		ts := now.Add(-10*time.Minute + time.Duration(i)*time.Minute)
		data = append(data,
			model.Datum{Metric: cpu("a"), Timestamp: ts, Agg: model.SingleValue(float64(i), ts)},
			model.Datum{Metric: cpu("b"), Timestamp: ts, Agg: model.SingleValue(10, ts)})
	}
	_, err := e.Put(context.Background(), "1", data)
	require.NoError(t, err)

	res, err := e.GetMetricData("1", []cloudwatch.DataQuery{
		{ID: "a", MetricStat: &cloudwatch.MetricStat{Metric: cpu("a"), Period: 5 * time.Minute, Stat: "Sum"}},
		{ID: "b", MetricStat: &cloudwatch.MetricStat{Metric: cpu("b"), Period: 5 * time.Minute, Stat: "Sum"}},
		{ID: "total", Expression: "a + b", ReturnData: true, Label: "Total"},
	}, now.Add(-10*time.Minute), now, false)
	require.NoError(t, err)
	require.Len(t, res, 1)
	assert.Equal(t, "Total", res[0].Label)
	assert.Equal(t, []float64{35 + 50, 10 + 50}, res[0].Values) // descending
	assert.True(t, res[0].Timestamps[0].After(res[0].Timestamps[1]))

	_, err = e.GetMetricData("1", []cloudwatch.DataQuery{{ID: "x", MetricStat: &cloudwatch.MetricStat{Metric: cpu("a"), Period: 7 * time.Second, Stat: "Sum"}}}, now.Add(-time.Hour), now, false)
	var ve *cloudwatch.ValidationError
	assert.ErrorAs(t, err, &ve)

	dps, err := e.GetMetricStatistics("1", cpu("a"), now.Add(-10*time.Minute), now, 10*time.Minute,
		[]string{"Average", "Maximum", "SampleCount"}, []string{"p50"}, "")
	require.NoError(t, err)
	require.Len(t, dps, 1)
	assert.Equal(t, 4.5, dps[0].Values["Average"])
	assert.Equal(t, 9.0, dps[0].Values["Maximum"])
	assert.Equal(t, 10.0, dps[0].Values["SampleCount"])
	assert.InDelta(t, 4.0, dps[0].Extended["p50"], 0.1)
	assert.Equal(t, "None", dps[0].Unit)
}

func TestNonFiniteValuesDoNotFailTheBatch(t *testing.T) {
	e := cloudwatch.New(memory.New(), cloudwatch.Options{})
	now := time.Now()
	res, err := e.Put(context.Background(), "1", []model.Datum{
		{Metric: cpu("nan"), Timestamp: now, Agg: model.StatisticSet(1, math.NaN(), 0, 0, now)},
		{Metric: cpu("big"), Timestamp: now, Agg: model.SingleValue(1.7e308, now)},
		{Metric: cpu("big"), Timestamp: now, Agg: model.SingleValue(1.7e308, now)},
		{Metric: cpu("ok"), Timestamp: now, Agg: model.SingleValue(1, now)},
	})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Dropped)
	_, err = e.GetSeries("1", cpu("ok"))
	assert.NoError(t, err)
}

func TestUnboundedRangesAreCheap(t *testing.T) {
	e := cloudwatch.New(memory.New(), cloudwatch.Options{})
	now := time.Now()
	_, err := e.Put(context.Background(), "1", []model.Datum{{Metric: cpu("a"), Timestamp: now, Agg: model.SingleValue(1, now)}})
	require.NoError(t, err)
	start := time.Now()
	b, err := e.Query("1", cpu("a").Hash(), time.Unix(0, 0), time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), time.Second)
	require.NoError(t, err)
	assert.Len(t, b, 1)
	assert.Less(t, time.Since(start), 5*time.Second)
	_, err = e.GetMetricData("1", []cloudwatch.DataQuery{{ID: "a", MetricStat: &cloudwatch.MetricStat{Metric: cpu("a"), Period: time.Second, Stat: "Sum"}}},
		now, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), false)
	var ve *cloudwatch.ValidationError
	assert.ErrorAs(t, err, &ve)
}
