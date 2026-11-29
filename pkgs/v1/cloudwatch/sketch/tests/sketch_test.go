package tests

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/sketch"
)

func TestQuantileWithinRelativeAccuracy(t *testing.T) {
	s := sketch.New()
	for i := 1; i <= 10000; i++ {
		s.Add(float64(i), 1)
	}
	for _, q := range []float64{0.5, 0.9, 0.99} {
		want := q * 10000
		assert.InEpsilon(t, want, s.Quantile(q), 0.02, "q=%v", q)
	}
}

func TestMergeEqualsCombinedInput(t *testing.T) {
	a, b, all := sketch.New(), sketch.New(), sketch.New()
	for i := 1; i <= 500; i++ {
		a.Add(float64(i), 1)
		all.Add(float64(i), 1)
	}
	for i := 501; i <= 1000; i++ {
		b.Add(float64(i), 2)
		all.Add(float64(i), 2)
	}
	a.Merge(b)
	assert.Equal(t, all.Count(), a.Count())
	assert.Equal(t, all.Quantile(0.95), a.Quantile(0.95))
}

func TestNegativeAndZeroValues(t *testing.T) {
	s := sketch.New()
	s.Add(-10, 1)
	s.Add(0, 1)
	s.Add(10, 1)
	assert.InEpsilon(t, -10, s.Quantile(0), 0.01)
	assert.Equal(t, 0.0, s.Quantile(0.5))
	assert.InEpsilon(t, 10, s.Quantile(1), 0.01)
}

func TestDatadogKeyMapping(t *testing.T) {
	// The Datadog agent maps 1.0 to key 1338 with its default config.
	assert.Equal(t, int32(1338), sketch.Key(1))
	assert.InEpsilon(t, 1.0, sketch.Value(1338), 1e-9)
	assert.InEpsilon(t, 100.0, sketch.Value(sketch.Key(100)), 0.01)
}

func TestJSONRoundTrip(t *testing.T) {
	s := sketch.New()
	s.Add(3.5, 2)
	s.Add(1000, 1)
	b, err := json.Marshal(s)
	require.NoError(t, err)
	var out sketch.Sketch
	require.NoError(t, json.Unmarshal(b, &out))
	assert.Equal(t, 3.0, out.Count())
	assert.Equal(t, s.Quantile(0.5), out.Quantile(0.5))
}

func TestEmptyQuantileIsNaN(t *testing.T) {
	assert.True(t, math.IsNaN(sketch.New().Quantile(0.5)))
}
