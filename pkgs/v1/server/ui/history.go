package ui

import (
	"fmt"
	"time"
)

// HistoryEntry is one event of a resource's change history (an alarm state
// change, a deployment step, an audit record), rendered by the shared
// "history" template as one row of a timeline, newest first.
type HistoryEntry struct {
	// Time is when the change happened. A zero time renders as "—".
	Time time.Time
	// Title says what happened, in the service's words ("Alarm updated from
	// OK to ALARM", "created version 3").
	Title string
	// Detail is optional supporting text (a reason, the changed flags).
	Detail string
	// Actor is who made the change (an access key ID, an IAM ARN, "ui");
	// empty when unknown.
	Actor string
	// Source names where the entry comes from when a timeline mixes several
	// resources or services ("OpenCloudWatch", "Deployment 4"); optional.
	Source string
	// Href optionally links the entry to the resource it is about.
	Href string
	// Tone colours the timeline dot: "ok", "danger", "warning", "info" or ""
	// (neutral).
	Tone string
}

// History is the data of the shared "history" template:
//
//	{{template "history" (history .Entries "No change recorded yet.")}}
//	{{template "history" (historyMore .Entries "No change recorded yet." "/audit" "Full audit log")}}
type History struct {
	Entries []HistoryEntry
	// Empty is the text shown when there is no entry.
	Empty string
	// MoreHref and MoreText link to the complete history when the timeline
	// shows only the latest entries.
	MoreHref string
	MoreText string
}

// NewHistory builds the data of the shared "history" template.
func NewHistory(entries []HistoryEntry, empty string) History {
	return History{Entries: entries, Empty: empty}
}

// NewHistoryMore is NewHistory with a link to the complete history.
func NewHistoryMore(entries []HistoryEntry, empty, moreHref, moreText string) History {
	return History{Entries: entries, Empty: empty, MoreHref: moreHref, MoreText: moreText}
}

// Ago renders a past time relative to now ("just now", "5 min ago",
// "3 h ago", "yesterday", "4 days ago"), or the date beyond a month. A zero
// time renders as "Never" (never "55 years ago"); a time in the future
// (clock skew between nodes) is "just now".
func Ago(t, now time.Time) string {
	if t.IsZero() {
		return Never
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	case d < 48*time.Hour:
		return "yesterday"
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%d days ago", int(d.Hours()/24))
	}
	return t.Local().Format("2006-01-02")
}

// historyTemplate renders a History as a timeline. Each entry shows its
// relative time with the exact time in a <time> element's title.
const historyTemplate = `{{define "history"}}{{if .Entries}}<ol class="oa-history">
{{range .Entries}}<li class="oa-history-item"{{if .Tone}} data-tone="{{.Tone}}"{{end}}>
<span class="oa-history-dot" aria-hidden="true"></span>
<div class="oa-history-body">
<p class="oa-history-title">{{if .Href}}<a href="{{.Href}}">{{.Title}}</a>{{else}}{{.Title}}{{end}}</p>
{{if .Detail}}<p class="oa-history-detail">{{.Detail}}</p>{{end}}
<p class="oa-history-meta">{{if .Source}}<span class="oa-history-source">{{.Source}}</span>{{end}}{{if .Time.IsZero}}<span>—</span>{{else}}<time datetime="{{.Time.UTC.Format "2006-01-02T15:04:05Z07:00"}}" title="{{fmtGoTime .Time}}">{{historyAgo .Time}}</time>{{end}}{{if .Actor}}<span class="oa-history-actor" title="{{.Actor}}">{{middle .Actor 40}}</span>{{end}}</p>
</div>
</li>
{{end}}</ol>
{{if .MoreHref}}<p class="oa-history-more"><a href="{{.MoreHref}}">{{.MoreText}}</a></p>{{end}}{{else}}<p class="empty-state">{{.Empty}}</p>{{end}}{{end}}`
