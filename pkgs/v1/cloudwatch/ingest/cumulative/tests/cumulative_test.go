package tests

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/ingest/cumulative"
)

func TestDeltaBaselineAndReset(t *testing.T) {
	now := time.Unix(1000, 0)
	tr := cumulative.NewWithClock(0, func() time.Time { return now })
	old := now.Add(-time.Hour).UnixNano()

	_, ok := tr.Delta("k", old, []float64{10})
	assert.False(t, ok, "first point of an old stream is the baseline")

	d, ok := tr.Delta("k", old, []float64{15})
	assert.True(t, ok)
	assert.Equal(t, []float64{5}, d)

	d, ok = tr.Delta("k", old, []float64{3})
	assert.True(t, ok)
	assert.Equal(t, []float64{3}, d, "decrease is a reset")

	d, _ = tr.Delta("k", now.UnixNano(), []float64{4})
	assert.Equal(t, []float64{4}, d, "new start time is a reset")
}

func TestDeltaNewStreamCountsFromStart(t *testing.T) {
	now := time.Unix(1000, 0)
	tr := cumulative.NewWithClock(0, func() time.Time { return now })
	d, ok := tr.Delta("k", now.Add(time.Second).UnixNano(), []float64{2, 7})
	assert.True(t, ok)
	assert.Equal(t, []float64{2, 7}, d)
}
