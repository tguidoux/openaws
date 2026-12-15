package tests

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

func renderHistory(t *testing.T, h ui.History) string {
	t.Helper()
	pages := ui.ParsePages(map[string]string{"p": `{{define "content"}}{{template "history" .Data}}{{end}}`}, nil)
	var b strings.Builder
	require.NoError(t, pages["p"].ExecuteTemplate(&b, "content", ui.Page{Data: h}))
	return b.String()
}

func TestHistoryRendersEntriesAsATimeline(t *testing.T) {
	at := time.Now().Add(-5 * time.Minute)
	html := renderHistory(t, ui.NewHistoryMore([]ui.HistoryEntry{
		{Time: at, Title: "Alarm updated from OK to ALARM", Detail: "Threshold crossed", Actor: "AKIAEXAMPLE", Tone: "danger", Source: "State change"},
		{Title: "Created", Href: "/x?a=1&b=2"},
	}, "Nothing yet.", "/audit", "Open the audit log"))

	assert.Contains(t, html, `<ol class="oa-history">`)
	assert.Contains(t, html, `data-tone="danger"`)
	assert.Contains(t, html, "Alarm updated from OK to ALARM")
	assert.Contains(t, html, "Threshold crossed")
	assert.Contains(t, html, "AKIAEXAMPLE")
	assert.Contains(t, html, "State change")
	assert.Contains(t, html, ">5 min ago</time>")
	assert.Contains(t, html, `datetime="`+at.UTC().Format(time.RFC3339)+`"`)
	assert.Contains(t, html, `<a href="/x?a=1&amp;b=2">Created</a>`)
	assert.Contains(t, html, "<span>—</span>", "an entry without time shows a dash")
	assert.Contains(t, html, `<a href="/audit">Open the audit log</a>`)
	assert.NotContains(t, html, "Nothing yet.")
}

func TestHistoryShowsTheEmptyText(t *testing.T) {
	html := renderHistory(t, ui.NewHistory(nil, "No change recorded yet."))
	assert.Contains(t, html, `<p class="empty-state">No change recorded yet.</p>`)
	assert.NotContains(t, html, "oa-history")
}

func TestAgo(t *testing.T) {
	assert.Equal(t, "Never", ui.Ago(time.Time{}, time.Now()), "never 55 years ago")
	assert.Equal(t, "just now", ui.Ago(time.Now(), time.Now()))
	assert.Equal(t, "3 h ago", ui.Ago(time.Now().Add(-3*time.Hour-time.Minute), time.Now()))
	assert.Equal(t, "yesterday", ui.Ago(time.Now().Add(-30*time.Hour), time.Now()))
	assert.Equal(t, "4 days ago", ui.Ago(time.Now().Add(-4*24*time.Hour-time.Hour), time.Now()))
	old := time.Date(2020, 1, 2, 12, 0, 0, 0, time.Local)
	assert.Equal(t, "2020-01-02", ui.Ago(old, time.Now()))
}
