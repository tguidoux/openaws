package tests

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

func TestFormatTimeHidesTheZeroTime(t *testing.T) {
	assert.Equal(t, ui.NoTime, ui.FormatTime(time.Time{}), "a missing timestamp never shows as 0001-01-01")
	assert.Equal(t, ui.Never, ui.FormatTimeOr(time.Time{}, ui.Never))
	assert.Equal(t, "—", ui.FormatTimeOr(time.Time{}, "—"))
	assert.Equal(t, "2024-05-06 07:08:09", ui.FormatTime(time.Date(2024, 5, 6, 7, 8, 9, 0, time.Local)))
}

func TestAgoNeverShowsAnAbsurdRelativeTime(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	assert.Equal(t, ui.Never, ui.Ago(time.Time{}, now), "a zero time is Never, not 55 years ago")
	assert.Equal(t, "just now", ui.Ago(now.Add(3*time.Second), now), "clock skew (a time in the future) is just now")
	assert.Equal(t, "just now", ui.Ago(now.Add(-30*time.Second), now))
	assert.Equal(t, "5 min ago", ui.Ago(now.Add(-5*time.Minute), now))
	assert.Equal(t, "3 h ago", ui.Ago(now.Add(-3*time.Hour), now))
	assert.Equal(t, "12 days ago", ui.Ago(now.Add(-12*24*time.Hour), now))
	assert.Equal(t, now.Add(-45*24*time.Hour).Local().Format("2006-01-02"), ui.Ago(now.Add(-45*24*time.Hour), now), "older than 30 days shows the date")
}
