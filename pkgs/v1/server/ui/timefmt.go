package ui

import (
	"time"
)

// NoTime is shown in place of a timestamp that is not set (a resource
// created before the field existed, an optional date left empty).
const NoTime = "—"

// Never is shown in place of a "last …" timestamp that has not happened yet
// (an access key never used, an image never pulled).
const Never = "Never"

// timeLayout is the absolute date and time format of every service UI.
const timeLayout = "2006-01-02 15:04:05"

// FormatTime renders t in local time ("2006-01-02 15:04:05"), or NoTime when
// t is the zero time, so a missing timestamp never shows as 0001-01-01.
func FormatTime(t time.Time) string {
	if t.IsZero() {
		return NoTime
	}
	return t.Local().Format(timeLayout)
}

// FormatTimeOr is FormatTime with the text shown for a zero time, e.g.
// FormatTimeOr(lastUsed, Never).
func FormatTimeOr(t time.Time, empty string) string {
	if t.IsZero() {
		return empty
	}
	return FormatTime(t)
}
