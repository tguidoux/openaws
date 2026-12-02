package ui

import (
	"bytes"
	"html/template"
	"sort"
	"strings"
)

// TopBar is the global console bar rendered at the top of every page: the
// openaws mark, the Services menu (registered services grouped by category,
// like a cloud console), the search trigger, the region and the theme switch.
//
// A standalone service UI renders a bar without services; the openaws console
// renders one listing every registered service and injects it above the
// service UIs it proxies (Console set), which hides the service's own bar.
type TopBar struct {
	// Brand is the display name next to the mark (console display name).
	Brand string
	// Services are listed in the Services menu, grouped by category.
	Services []ServiceLink
	// Links are the account menu entries (Access keys, Settings).
	Links []NavLink
	// Active is the key of the active service or link.
	Active string
	// Region and Account are shown as read-only context on the right.
	Region  string
	Account string
	// SignOut shows the Sign out action in the account menu.
	SignOut bool
	// Console marks the bar injected by the openaws console.
	Console bool
}

// ServiceLink is one service in the Services menu.
type ServiceLink struct {
	Name        string
	Title       string
	Description string
	Href        string
}

// ServiceGroup is a category of services in the Services menu.
type ServiceGroup struct {
	Category string
	Services []ServiceLink
}

// serviceCategories maps each known service to its console category, the way
// cloud consoles group their services.
var serviceCategories = map[string]string{
	"s3":         "Storage",
	"ecr":        "Containers",
	"sqs":        "Application integration",
	"sns":        "Application integration",
	"ssm":        "Management and governance",
	"cloudwatch": "Management and governance",
	"flags":      "Management and governance",
	"codedeploy": "Developer tools",
	"tickets":    "Developer tools",
	"iam":        "Security, identity and compliance",
}

// categoryOrder is the order of the categories in the Services menu.
var categoryOrder = []string{
	"Storage",
	"Containers",
	"Application integration",
	"Management and governance",
	"Developer tools",
	"Security, identity and compliance",
	"Other",
}

// serviceGlyphs are the short labels on the service tiles.
var serviceGlyphs = map[string]string{
	"cloudwatch": "CW",
	"codedeploy": "CD",
	"flags":      "FL",
	"tickets":    "TK",
}

// ServiceCategory returns the console category of a service ("Other" when
// unknown).
func ServiceCategory(name string) string {
	if c, ok := serviceCategories[name]; ok {
		return c
	}
	return "Other"
}

// ServiceGlyph returns the short label shown on a service tile.
func ServiceGlyph(name string) string {
	if g, ok := serviceGlyphs[name]; ok {
		return g
	}
	if len(name) <= 3 {
		return strings.ToUpper(name)
	}
	return strings.ToUpper(name[:2])
}

// CategorySlug returns the CSS key of a category (its tile colour).
func CategorySlug(category string) string {
	switch category {
	case "Storage":
		return "storage"
	case "Containers":
		return "containers"
	case "Application integration":
		return "integration"
	case "Management and governance":
		return "management"
	case "Developer tools":
		return "devtools"
	case "Security, identity and compliance":
		return "security"
	}
	return "other"
}

// GroupServices groups services by category in console order, each group
// sorted by title.
func GroupServices(services []ServiceLink) []ServiceGroup {
	byCat := map[string][]ServiceLink{}
	for _, s := range services {
		c := ServiceCategory(s.Name)
		byCat[c] = append(byCat[c], s)
	}
	var out []ServiceGroup
	for _, c := range categoryOrder {
		list := byCat[c]
		if len(list) == 0 {
			continue
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Title < list[j].Title })
		out = append(out, ServiceGroup{Category: c, Services: list})
	}
	return out
}

// topBarHTML is the global console frame: the left sidebar's head (brand,
// collapse, search), the Services list and the foot (theme, account). The
// layout places the page's service navigation between the head and the
// Services list, so the bar and the navigation read as one sidebar.
const topBarHTML = `<div class="oa-bar-wrap{{if .Console}} oa-console-wrap{{end}}"><a class="oa-skip" href="#main">Skip to content</a>` +
	`<div class="oa-side-head{{if .Console}} openaws-console-bar{{end}}">` +
	`<div class="oa-side-brand"><a class="oa-brand" href="/" aria-label="{{.Brand}} home"><span class="oa-mark" aria-hidden="true">oa</span><span class="oa-brand-name">{{.Brand}}</span></a>` +
	`<button type="button" class="btn btn-icon oa-side-toggle" data-sidebar-toggle aria-label="Collapse sidebar" aria-pressed="false" title="Collapse sidebar"><svg viewBox="0 0 16 16" aria-hidden="true"><rect x="2.5" y="3" width="11" height="10" rx="2"/><path d="M6.5 3v10"/></svg></button></div>` +
	`<button type="button" class="oa-search" data-cmd-open aria-label="Search services and pages" hidden>` +
	`<svg viewBox="0 0 16 16" aria-hidden="true"><circle cx="7" cy="7" r="4.5"/><path d="m10.5 10.5 3 3"/></svg><span class="oa-search-label">Search</span><kbd>/</kbd></button>` +
	`</div>` +
	`{{if .Groups}}<nav class="oa-side-services" aria-label="Services"><p class="oa-side-heading">Services</p><div class="oa-side-list" data-fluid>` +
	`{{range .Groups}}{{range .Services}}<a class="oa-side-item{{if eq $.Active .Name}} active{{end}}" href="{{.Href}}" title="{{.Title}}" data-cmd="{{.Title}}" data-cmd-group="Services" data-cmd-hint="{{.Description}}"{{if eq $.Active .Name}} aria-current="page"{{end}}>` +
	`<span class="oa-glyph" data-cat="{{slug .Name}}" aria-hidden="true">{{glyph .Name}}</span><span class="oa-side-label">{{.Title}}</span></a>{{end}}{{end}}` +
	`</div></nav>{{end}}` +
	`<div class="oa-side-foot">` +
	`{{if or .Links .SignOut .Region}}<details class="oa-menu oa-account-menu" data-menu>` +
	`<summary class="oa-side-btn oa-account-btn{{if .LinkActive}} active{{end}}" aria-label="Account menu"><span class="oa-avatar" aria-hidden="true">{{initials .Brand}}</span><span class="oa-account-text"><span class="oa-account-name">{{.Brand}}</span><span class="oa-account-sub">{{if .Account}}{{.Account}}{{else}}Account{{end}}</span></span></summary>` +
	`<div class="oa-menu-panel oa-account-panel">` +
	`{{if .Account}}<div class="oa-account-head"><span class="oa-menu-desc">Account ID</span><span class="mono">{{.Account}}</span></div>{{end}}` +
	`{{if .Region}}<div class="oa-account-head"><span class="oa-menu-desc">Default region</span><span class="mono">{{.Region}}</span></div>{{end}}` +
	`<div class="oa-menu-list" data-fluid>{{range .Links}}<a class="oa-menu-item{{if eq $.Active .Key}} active{{end}}" href="{{.Href}}" data-cmd="{{.Text}}" data-cmd-group="Console"{{if eq $.Active .Key}} aria-current="page"{{end}}><span class="oa-menu-title">{{.Text}}</span></a>{{end}}</div>` +
	`{{if .SignOut}}<form method="POST" action="/logout" class="oa-account-foot"><button type="submit" class="btn btn-secondary btn-sm">Sign out</button></form>{{end}}` +
	`</div></details>{{else}}<span class="oa-side-spacer"></span>{{end}}` +
	`{{theme}}` +
	`</div></div>`

var topBarTemplate = template.Must(template.New("topbar").Funcs(template.FuncMap{
	"glyph":    ServiceGlyph,
	"slug":     func(name string) string { return CategorySlug(ServiceCategory(name)) },
	"theme":    func() template.HTML { return template.HTML(ThemeToggle) },
	"initials": Initials,
}).Parse(topBarHTML))

// RenderTopBar renders the global console bar. The openaws console injects
// the same markup above the service UIs it proxies.
func RenderTopBar(tb TopBar) string {
	if tb.Brand == "" {
		tb.Brand = "openaws"
	}
	var buf bytes.Buffer
	data := struct {
		TopBar
		Groups      []ServiceGroup
		ActiveTitle string
		LinkActive  bool
	}{TopBar: tb, Groups: GroupServices(tb.Services)}
	for _, s := range tb.Services {
		if s.Name == tb.Active {
			data.ActiveTitle = s.Title
		}
	}
	for _, l := range tb.Links {
		if l.Key == tb.Active {
			data.LinkActive = true
		}
	}
	if err := topBarTemplate.Execute(&buf, data); err != nil {
		return ""
	}
	return buf.String()
}

// TopBarHTML renders the page's top bar: Base.TopBar when set (the console),
// otherwise the standalone bar of a service UI.
func (b Base) TopBarHTML() template.HTML {
	tb := TopBar{}
	if b.TopBar != nil {
		tb = *b.TopBar
	}
	return template.HTML(RenderTopBar(tb))
}

// Initials returns up to two uppercase initials of a name ("Mistral AI" ->
// "MA", "openaws" -> "OP") for avatars and the collapsed sidebar.
func Initials(name string) string {
	words := strings.FieldsFunc(name, func(r rune) bool { return r == ' ' || r == '-' || r == '_' })
	var out []rune
	for _, w := range words {
		r := []rune(w)
		out = append(out, r[0])
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 1 {
		if r := []rune(words[0]); len(r) > 1 {
			out = append(out, r[1])
		}
	}
	if len(out) == 0 {
		return "O"
	}
	return strings.ToUpper(string(out))
}

// ShowNavTitle reports whether the side navigation shows the service name
// as its heading (not on the console's own pages, where the brand says it).
func (b Base) ShowNavTitle() bool {
	return b.TopBar == nil || b.TopBar.Console || b.TopBar.Brand != b.ServiceName
}

// ShowSideNav reports whether the page has a service navigation (pages
// before sign-in have none).
func (b Base) ShowSideNav() bool {
	return len(b.NavLinks) > 0 || !b.HideBuiltinLinks
}
