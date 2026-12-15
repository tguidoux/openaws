package ui

import (
	"fmt"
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

// Ago renders t relative to now ("just now", "5m ago", "3h ago", "12d ago"),
// and the date ("Jan 2, 2006") once it is more than 30 days old. A zero t is
// Never; a time in the future (clock skew between nodes) is "just now"
// rather than a negative duration.
func Ago(t, now time.Time) string {
	if t.IsZero() {
		return Never
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
	return t.Local().Format("Jan 2, 2006")
}
