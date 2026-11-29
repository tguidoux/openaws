package tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/metricmath"
)

func env() metricmath.Env {
	data := map[string]metricmath.Series{
		"m1": {ID: "m1", Times: []int64{60, 120, 180}, Values: []float64{1, 2, 3}},
		"m2": {ID: "m2", Times: []int64{60, 180}, Values: []float64{10, 30}},
	}
	return metricmath.Env{
		IDs:    []string{"m1", "m2"},
		Period: 60,
		Lookup: func(id string) (metricmath.Series, bool) { s, ok := data[id]; return s, ok },
	}
}

func TestArithmeticJoinsOnTimestamps(t *testing.T) {
	out, err := metricmath.Eval("(m1 + m2) * 2", env())
	require.NoError(t, err)
	require.Len(t, out, 1)
	assert.Equal(t, []int64{60, 180}, out[0].Times)
	assert.Equal(t, []float64{22, 66}, out[0].Values)
}

func TestFunctions(t *testing.T) {
	out, err := metricmath.Eval("SUM(METRICS())", env())
	require.NoError(t, err)
	assert.Equal(t, []float64{11, 2, 33}, out[0].Values)

	out, err = metricmath.Eval("RATE(m1)", env())
	require.NoError(t, err)
	assert.InDeltaSlice(t, []float64{1.0 / 60, 1.0 / 60}, out[0].Values, 1e-9)

	out, err = metricmath.Eval("FILL(m2, 0)", env())
	require.NoError(t, err)
	assert.Equal(t, []float64{10, 0, 30}, out[0].Values)

	out, err = metricmath.Eval("m1 / PERIOD(m1)", env())
	require.NoError(t, err)
	assert.InDelta(t, 3.0/60, out[0].Values[2], 1e-9)
}

func TestErrors(t *testing.T) {
	_, err := metricmath.Eval("m3 + 1", env())
	assert.Error(t, err)
	_, err = metricmath.Eval("1 + 2", env())
	assert.Error(t, err)
	_, err = metricmath.Eval("FOO(m1)", env())
	assert.Error(t, err)
	_, err = metricmath.Eval("m1 +", env())
	assert.Error(t, err)
}
