package tests

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/promql"
)

type memStorage []promql.Series

func (m memStorage) Select(_ context.Context, ms []*promql.Matcher, mint, maxt int64) ([]promql.Series, error) {
	var out []promql.Series
	for _, s := range m {
		if !promql.MatchLabels(ms, s.Labels) {
			continue
		}
		var pts []promql.Point
		for _, p := range s.Points {
			if p.T >= mint && p.T <= maxt {
				pts = append(pts, p)
			}
		}
		out = append(out, promql.Series{Labels: s.Labels, Points: pts})
	}
	return out, nil
}

var t0 = time.Unix(1700000000, 0)

// counter grows by 1/s, sampled every 15s for 10 minutes.
func counter(job, instance string, perSec float64) promql.Series {
	s := promql.Series{Labels: promql.NewLabels(map[string]string{"__name__": "http_requests_total", "job": job, "instance": instance})}
	for i := 0; i <= 40; i++ {
		s.Points = append(s.Points, promql.Point{T: t0.Add(time.Duration(i*15) * time.Second).UnixMilli(), V: float64(i*15) * perSec})
	}
	return s
}

func gauge(name string, v float64) promql.Series {
	s := promql.Series{Labels: promql.NewLabels(map[string]string{"__name__": name})}
	for i := 0; i <= 40; i++ {
		s.Points = append(s.Points, promql.Point{T: t0.Add(time.Duration(i*15) * time.Second).UnixMilli(), V: v})
	}
	return s
}

func store() memStorage {
	return memStorage{counter("api", "a", 1), counter("api", "b", 2), counter("db", "c", 3), gauge("up", 1), gauge("mem", 100)}
}

var eng = &promql.Engine{}

func instant(t *testing.T, q string) promql.Result {
	r, err := eng.InstantQuery(context.Background(), store(), q, t0.Add(10*time.Minute))
	require.NoError(t, err, q)
	return r
}

func TestSelectorsAndMatchers(t *testing.T) {
	r := instant(t, `http_requests_total{job="api"}`)
	assert.Equal(t, promql.ValueVector, r.Type)
	assert.Len(t, r.Vector, 2)
	r = instant(t, `{__name__=~"http_.*", instance!~"a|b"}`)
	require.Len(t, r.Vector, 1)
	assert.Equal(t, "c", r.Vector[0].Labels.Get("instance"))
	assert.Equal(t, 1800.0, r.Vector[0].Points[0].V)
}

func TestRateAndAggregation(t *testing.T) {
	r := instant(t, `sum by (job) (rate(http_requests_total[5m]))`)
	require.Len(t, r.Vector, 2)
	got := map[string]float64{}
	for _, s := range r.Vector {
		got[s.Labels.Get("job")] = s.Points[0].V
		assert.Empty(t, s.Labels.Get("__name__"))
	}
	assert.InDelta(t, 3, got["api"], 0.01)
	assert.InDelta(t, 3, got["db"], 0.01)

	r = instant(t, `increase(http_requests_total{instance="a"}[1m])`)
	assert.InDelta(t, 60, r.Vector[0].Points[0].V, 0.01)

	r = instant(t, `topk(1, http_requests_total)`)
	require.Len(t, r.Vector, 1)
	assert.Equal(t, "c", r.Vector[0].Labels.Get("instance"))

	r = instant(t, `count without (instance) (http_requests_total)`)
	assert.Len(t, r.Vector, 2)
}

func TestBinaryOperators(t *testing.T) {
	r := instant(t, `mem / 2 + up * 10`)
	require.Len(t, r.Vector, 1, "both sides match on the empty label set once __name__ is dropped")
	assert.Equal(t, 60.0, r.Vector[0].Points[0].V)
	r = instant(t, `mem / on() up`)
	require.Len(t, r.Vector, 1)
	assert.Equal(t, 100.0, r.Vector[0].Points[0].V)
	r = instant(t, `http_requests_total > 1000`)
	assert.Len(t, r.Vector, 2)
	r = instant(t, `http_requests_total > bool 1000`)
	assert.Len(t, r.Vector, 3)
	r = instant(t, `1 + 2 * 3 ^ 2`)
	assert.Equal(t, promql.ValueScalar, r.Type)
	assert.Equal(t, 19.0, r.Scalar.V)
	r = instant(t, `http_requests_total{job="api"} unless http_requests_total{instance="a"}`)
	assert.Len(t, r.Vector, 1)
	r = instant(t, `-mem`)
	assert.Equal(t, -100.0, r.Vector[0].Points[0].V)
}

func TestFunctions(t *testing.T) {
	assert.Equal(t, 100.0, instant(t, `max_over_time(mem[5m])`).Vector[0].Points[0].V)
	assert.Equal(t, 20.0, instant(t, `count_over_time(mem[5m])`).Vector[0].Points[0].V)
	assert.Equal(t, 10.0, instant(t, `sqrt(mem)`).Vector[0].Points[0].V)
	assert.Equal(t, 1.0, instant(t, `absent(nonexistent{job="x"})`).Vector[0].Points[0].V)
	assert.Equal(t, "x", instant(t, `absent(nonexistent{job="x"})`).Vector[0].Labels.Get("job"))
	assert.Empty(t, instant(t, `absent(mem)`).Vector)
	r := instant(t, `label_replace(up, "foo", "$1", "__name__", "(u).*")`)
	assert.Equal(t, "u", r.Vector[0].Labels.Get("foo"))
	assert.InDelta(t, float64(t0.Add(10*time.Minute).Unix()), instant(t, `time()`).Scalar.V, 0.001)
	r = instant(t, `mem[1m]`)
	assert.Equal(t, promql.ValueMatrix, r.Type)
	assert.Len(t, r.Matrix[0].Points, 4)
}

func TestRangeQuery(t *testing.T) {
	r, err := eng.RangeQuery(context.Background(), store(), `rate(http_requests_total{instance="b"}[1m])`,
		t0.Add(2*time.Minute), t0.Add(4*time.Minute), time.Minute)
	require.NoError(t, err)
	require.Len(t, r.Matrix, 1)
	require.Len(t, r.Matrix[0].Points, 3)
	for _, p := range r.Matrix[0].Points {
		assert.InDelta(t, 2, p.V, 0.01)
	}
	_, err = eng.RangeQuery(context.Background(), store(), `mem[1m]`, t0, t0.Add(time.Minute), time.Minute)
	assert.Error(t, err)
}

func TestLookbackAndOffset(t *testing.T) {
	r, err := eng.InstantQuery(context.Background(), store(), `mem`, t0.Add(30*time.Minute))
	require.NoError(t, err)
	assert.Empty(t, r.Vector, "older than the 5m lookback")
	r, err = eng.InstantQuery(context.Background(), store(), `mem offset 20m`, t0.Add(30*time.Minute))
	require.NoError(t, err)
	assert.Len(t, r.Vector, 1)
}

func TestParseErrors(t *testing.T) {
	for _, q := range []string{`sum(`, `foo{bar=}`, `rate(foo)`, `unknownfn(foo)`, `{}`, `foo[5m:1m]`, `1 > 2`} {
		_, err := eng.InstantQuery(context.Background(), store(), q, t0)
		assert.Error(t, err, q)
	}
}

func TestSanitize(t *testing.T) {
	assert.Equal(t, "system_load_1", promql.SanitizeMetricName("system.load.1"))
	assert.Equal(t, "_5xx", promql.SanitizeLabelName("5xx"))
	assert.Equal(t, "a:b", promql.SanitizeMetricName("a:b"))
}

func TestDeepNestingIsRejected(t *testing.T) {
	q := strings.Repeat("(", 10000) + "1" + strings.Repeat(")", 10000)
	_, err := eng.InstantQuery(context.Background(), store(), q, t0)
	assert.Error(t, err)
	_, err = eng.InstantQuery(context.Background(), store(), strings.Repeat("-", 10000)+"1", t0)
	assert.Error(t, err)
}
