package tests

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
)

func TestMetricIDIsOrderIndependent(t *testing.T) {
	a := model.NewMetricID("NS", "m", []model.Dimension{{Name: "b", Value: "2"}, {Name: "a", Value: "1"}})
	b := model.NewMetricID("NS", "m", []model.Dimension{{Name: "a", Value: "1"}, {Name: "b", Value: "2"}})
	assert.Equal(t, a.Hash(), b.Hash())
	assert.Equal(t, "a", a.Dimensions[0].Name)
	c := model.NewMetricID("NS", "m", []model.Dimension{{Name: "a", Value: "1"}})
	assert.NotEqual(t, a.Hash(), c.Hash())
}

func TestAggMerge(t *testing.T) {
	now := time.Now()
	a := model.SingleValue(10, now)
	b := model.WeightedValues([]float64{1, 100}, []float64{2, 1}, now.Add(time.Second))
	m := a.Merge(b)
	assert.Equal(t, 4.0, m.Count)
	assert.Equal(t, 112.0, m.Sum)
	assert.Equal(t, 1.0, m.Min)
	assert.Equal(t, 100.0, m.Max)
	assert.Equal(t, 28.0, m.Average())
	assert.Equal(t, 4.0, m.Sketch.Count())
	// a is not mutated by Merge.
	assert.Equal(t, 1.0, a.Sketch.Count())
}

func TestStatisticSetHasNoPercentile(t *testing.T) {
	a := model.StatisticSet(3, 30, 5, 15, time.Now())
	p, err := model.ParseStat("p90")
	require.NoError(t, err)
	_, ok := p.Compute(a)
	assert.False(t, ok)
	avg, _ := model.ParseStat("Average")
	v, ok := avg.Compute(a)
	assert.True(t, ok)
	assert.Equal(t, 10.0, v)
}

func TestParseAndComputeExtendedStats(t *testing.T) {
	values := make([]float64, 100)
	for i := range values {
		values[i] = float64(i + 1)
	}
	a := model.WeightedValues(values, nil, time.Now())
	for name, want := range map[string]float64{"p50": 50, "p99.9": 100, "tm(10%:90%)": 50.5, "IQM": 50.5, "tc90": 90} {
		s, err := model.ParseStat(name)
		require.NoError(t, err, name)
		got, ok := s.Compute(a)
		require.True(t, ok, name)
		assert.InEpsilon(t, want, got, 0.05, name)
	}
	_, err := model.ParseStat("p101")
	assert.Error(t, err)
	_, err = model.ParseStat("Median")
	assert.Error(t, err)
}

func TestDimensionBuilder(t *testing.T) {
	b := model.NewDimensionBuilder()
	b.AddTag("env:prod")
	b.AddTag("role:web")
	b.AddTag("role:db")
	b.AddTag("canary")
	b.AddTag("cloudwatch.namespace:MyApp")
	dims, truncated := b.Dimensions()
	assert.False(t, truncated)
	assert.Equal(t, []model.Dimension{{Name: "canary", Value: "true"}, {Name: "env", Value: "prod"}, {Name: "role", Value: "db,web"}}, dims)
	assert.Equal(t, "MyApp", b.Namespace("Datadog"))
}

func TestNormalizeUnit(t *testing.T) {
	assert.Equal(t, "Milliseconds", model.NormalizeUnit("ms"))
	assert.Equal(t, "Bytes", model.NormalizeUnit("byte"))
	assert.Equal(t, "Count", model.NormalizeUnit("{requests}"))
	assert.Equal(t, "Seconds", model.NormalizeUnit("Seconds"))
	assert.Equal(t, "None", model.NormalizeUnit("furlong"))
}
