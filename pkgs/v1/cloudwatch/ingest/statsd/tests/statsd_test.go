package tests

import (
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/statsd"
	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
)

func TestParseLine(t *testing.T) {
	s, err := statsd.ParseLine("page.views:1|c|@0.5|#env:prod,web")
	require.NoError(t, err)
	require.Len(t, s, 1)
	assert.Equal(t, 0.5, s[0].Rate)
	assert.Equal(t, []string{"env:prod", "web"}, s[0].Tags)

	s, err = statsd.ParseLine("lat:1:2:3|ms|T1700000000")
	require.NoError(t, err)
	assert.Len(t, s, 3)
	assert.Equal(t, int64(1700000000), s[0].Timestamp.Unix())

	s, err = statsd.ParseLine("temp:-5|g")
	require.NoError(t, err)
	assert.True(t, s[0].Relative)

	_, err = statsd.ParseLine("_e{5,4}:title|text")
	assert.ErrorIs(t, err, statsd.ErrIgnored)
	for _, bad := range []string{"novalue|c", "x:1", "x:abc|c", "x:1|zz", "x:1|c|@2"} {
		_, err = statsd.ParseLine(bad)
		assert.Error(t, err, bad)
	}
}

func TestAggregator(t *testing.T) {
	a := statsd.NewAggregator("StatsD")
	for _, l := range []string{"hits:1|c|@0.1", "hits:2|c", "temp:10|g", "temp:+5|g", "lat:10|ms", "lat:20|ms", "users:a|s", "users:b|s", "users:a|s", "x:1|g|#cloudwatch.namespace:Custom"} {
		s, err := statsd.ParseLine(l)
		require.NoError(t, err, l)
		a.Add(s)
	}
	now := time.Unix(1700000000, 0)
	out := a.Flush(now)
	require.Len(t, out, 5)
	byName := map[string]model.Datum{}
	for _, d := range out {
		byName[d.Metric.MetricName] = d
	}
	assert.Equal(t, 12.0, byName["hits"].Agg.Sum)
	assert.Equal(t, model.KindCounter, byName["hits"].Kind)
	assert.Equal(t, 15.0, byName["temp"].Agg.Last)
	assert.Equal(t, 15.0, byName["lat"].Agg.Average())
	assert.Equal(t, "Milliseconds", byName["lat"].Unit)
	assert.Equal(t, 2.0, byName["users"].Agg.Last)
	assert.Equal(t, "Custom", byName["x"].Metric.Namespace)
	assert.Empty(t, a.Flush(now))

	// Relative gauges continue from the last flushed value.
	s, _ := statsd.ParseLine("temp:-3|g")
	a.Add(s)
	out = a.Flush(now)
	sort.Slice(out, func(i, j int) bool { return out[i].Metric.MetricName < out[j].Metric.MetricName })
	assert.Equal(t, 12.0, out[0].Agg.Last)
}
