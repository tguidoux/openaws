package ui

import (
	"fmt"
	"hash/fnv"
	"html/template"
	"slices"
	"strings"
	"time"

	"github.com/tguidoux/openaws/pkgs/v1/tickets"
	"github.com/tguidoux/openaws/pkgs/v1/tickets/types"
)

// funcs returns the template helpers of the OpenTickets UI.
func funcs() template.FuncMap {
	return template.FuncMap{
		"priorityLabel": priorityLabel,
		"priorityIcon":  priorityIcon,
		"stateIcon":     stateIcon,
		"stateTypeIcon": func(t string) template.HTML { return stateIconSVG(t, stateTypeColor(t)) },
		"stateTypeName": stateTypeName,
		"initials":      initials,
		"avatarColor":   avatarColor,
		"color":         safeColor,
		"ago":           ago,
		"fmtDay":        fmtDay,
		"fmtDate":       fmtDate,
		"fmtInputDate":  fmtInputDate,
		"overdue":       overdue,
		"estimate":      estimate,
		"has":           slices.Contains[[]string],
		"dict":          dict,
		"priorities":    func() []string { return tickets.Priorities },
		"stateTypes":    func() []string { return tickets.StateTypes },
		"projectStates": func() []string {
			return []string{tickets.ProjectPlanned, tickets.ProjectStarted, tickets.ProjectPaused, tickets.ProjectCompleted, tickets.ProjectCanceled}
		},
		"projectStateName": projectStateName,
		"roles":            func() []string { return []string{tickets.RoleAdmin, tickets.RoleMember, tickets.RoleGuest} },
		"eventTypes":       func() []string { return tickets.EventResourceTypes },
		"relationName":     relationName,
		"title":            titleCase,
		"lower":            strings.ToLower,
		"pct":              func(p *tickets.Progress) float64 { return progressPct(p) },
	}
}

func dict(kv ...any) (map[string]any, error) {
	if len(kv)%2 != 0 {
		return nil, fmt.Errorf("dict needs key/value pairs")
	}
	m := make(map[string]any, len(kv)/2)
	for i := 0; i < len(kv); i += 2 {
		k, ok := kv[i].(string)
		if !ok {
			return nil, fmt.Errorf("dict keys must be strings")
		}
		m[k] = kv[i+1]
	}
	return m, nil
}

func priorityLabel(p string) string {
	switch p {
	case tickets.PriorityUrgent:
		return "Urgent"
	case tickets.PriorityHigh:
		return "High"
	case tickets.PriorityMedium:
		return "Medium"
	case tickets.PriorityLow:
		return "Low"
	}
	return "No priority"
}

// priorityIcon renders Linear-style priority bars (or the urgent badge).
func priorityIcon(p string) template.HTML {
	if p == tickets.PriorityUrgent {
		return `<svg class="ot-icon ot-prio-urgent" viewBox="0 0 16 16" aria-hidden="true"><rect x="1" y="1" width="14" height="14" rx="3" fill="currentColor"/><path d="M8 4v5M8 11.2v.6" stroke="var(--bg-card)" stroke-width="1.8" stroke-linecap="round"/></svg>`
	}
	level := map[string]int{tickets.PriorityHigh: 3, tickets.PriorityMedium: 2, tickets.PriorityLow: 1}[p]
	if level == 0 {
		return `<svg class="ot-icon ot-prio-none" viewBox="0 0 16 16" aria-hidden="true"><path d="M3 8h2M7 8h2M11 8h2" stroke="currentColor" stroke-width="1.6" stroke-linecap="round"/></svg>`
	}
	var b strings.Builder
	b.WriteString(`<svg class="ot-icon ot-prio" viewBox="0 0 16 16" aria-hidden="true">`)
	for i := 0; i < 3; i++ {
		h := 4 + i*3
		opacity := "1"
		if i >= level {
			opacity = "0.3"
		}
		fmt.Fprintf(&b, `<rect x="%d" y="%d" width="3" height="%d" rx="1" fill="currentColor" opacity="%s"/>`, 2+i*4, 13-h, h, opacity)
	}
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

func stateIcon(s *tickets.WorkflowState) template.HTML {
	if s == nil {
		return stateIconSVG(tickets.StateUnstarted, "var(--text-muted)")
	}
	return stateIconSVG(s.Type, s.Color)
}

// stateIconSVG renders the Linear status glyphs: dashed circle (backlog),
// empty circle (unstarted), half-filled (started), check (completed), cross
// (canceled). color is a validated #rrggbb value or a CSS variable.
func stateIconSVG(typ, color string) template.HTML {
	c := template.HTMLEscapeString(color)
	var body string
	switch typ {
	case tickets.StateBacklog:
		body = `<circle cx="8" cy="8" r="6" fill="none" stroke="` + c + `" stroke-width="1.5" stroke-dasharray="2.2 1.9"/>`
	case tickets.StateStarted:
		body = `<circle cx="8" cy="8" r="6" fill="none" stroke="` + c + `" stroke-width="1.5"/><path d="M8 4.5a3.5 3.5 0 0 1 0 7z" fill="` + c + `"/>`
	case tickets.StateCompleted:
		body = `<circle cx="8" cy="8" r="7" fill="` + c + `"/><path d="M5 8.2l2 2 4-4.2" fill="none" stroke="var(--bg-card)" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>`
	case tickets.StateCanceled:
		body = `<circle cx="8" cy="8" r="7" fill="` + c + `"/><path d="M5.6 5.6l4.8 4.8M10.4 5.6l-4.8 4.8" stroke="var(--bg-card)" stroke-width="1.6" stroke-linecap="round"/>`
	default:
		body = `<circle cx="8" cy="8" r="6" fill="none" stroke="` + c + `" stroke-width="1.5"/>`
	}
	return template.HTML(`<svg class="ot-icon" viewBox="0 0 16 16" aria-hidden="true">` + body + `</svg>`)
}

// stateTypeColor is the theme colour of a workflow state without a colour
// of its own (shared tokens, so it follows the dark and light themes).
func stateTypeColor(t string) string {
	switch t {
	case tickets.StateStarted:
		return "var(--warn)"
	case tickets.StateCompleted:
		return "var(--ok)"
	case tickets.StateBacklog, tickets.StateCanceled:
		return "var(--ink-muted)"
	}
	return "var(--ink-2)"
}

func stateTypeName(t string) string {
	switch t {
	case tickets.StateBacklog:
		return "Backlog"
	case tickets.StateUnstarted:
		return "Todo"
	case tickets.StateStarted:
		return "In Progress"
	case tickets.StateCompleted:
		return "Done"
	case tickets.StateCanceled:
		return "Canceled"
	}
	return t
}

func projectStateName(s string) string {
	return titleCase(s)
}

func relationName(t string) string {
	switch t {
	case tickets.RelationBlocks:
		return "Blocks"
	case tickets.RelationBlockedBy:
		return "Blocked by"
	case tickets.RelationDuplicate:
		return "Duplicate of"
	case tickets.RelationDuplicatedBy:
		return "Duplicated by"
	}
	return "Related to"
}

func titleCase(s string) string {
	s = strings.ReplaceAll(strings.ToLower(s), "_", " ")
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func initials(name string) string {
	fields := strings.FieldsFunc(name, func(r rune) bool { return r == ' ' || r == '.' || r == '@' || r == '-' || r == '_' })
	out := ""
	for _, f := range fields {
		out += strings.ToUpper(string([]rune(f)[0]))
		if len([]rune(out)) == 2 {
			break
		}
	}
	if out == "" {
		return "?"
	}
	return out
}

func avatarColor(id string) template.CSS {
	h := fnv.New32a()
	h.Write([]byte(id))
	// Hues 0-219 and 320-359: avatars never take the violet range.
	hue := h.Sum32() % 260
	if hue >= 220 {
		hue += 100
	}
	// OKLCH keeps the same perceived lightness on every hue, so the white
	// initials stay above 4.5:1 (HSL yellows and greens fell to ~2:1).
	return template.CSS(fmt.Sprintf("oklch(0.5 0.13 %d)", hue))
}

func ago(ts *types.Timestamp) string {
	if ts == nil {
		return ""
	}
	d := time.Since(ts.Time)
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
	return ts.Local().Format("Jan 2, 2006")
}

func fmtDay(ts *types.Timestamp) string {
	if ts == nil {
		return ""
	}
	return ts.Local().Format("Jan 2")
}

func fmtInputDate(ts *types.Timestamp) string {
	if ts == nil {
		return ""
	}
	return ts.Local().Format(time.DateOnly)
}

func fmtDate(date string) string {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	if t.Year() == time.Now().Year() {
		return t.Format("Jan 2")
	}
	return t.Format("Jan 2, 2006")
}

func overdue(date string) bool {
	return date != "" && date < time.Now().Format(time.DateOnly)
}

func estimate(v *int) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(*v)
}

func progressPct(p *tickets.Progress) float64 {
	if p == nil {
		return 0
	}
	return p.Percent
}
