package ui

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Sorting and paging of list pages.
//
// Both are progressive: the page works without JavaScript (the column
// headers are links and the pager is a GET form), and the lists are sorted
// and sliced on the server so the pattern fits every list, whatever its
// size.
//
// A handler builds the list state from the request, sorts and slices:
//
//	st := ui.NewList(r, "name", []string{"name", "modified"}, len(rows))
//	ui.SortBy(rows, st.Sort, func(it row) ui.SortKey { return ui.SortKey{Text: it.Name} })
//	rows = ui.PageSlice(rows, st.Page)
//	// data: {"List": st, "Rows": rows}
//
// and the template renders the headers and the pager:
//
//	<thead><tr>{{selectCell ""}}{{sortHeader .List "name" "Name"}}{{sortHeader .List "modified" "Last modified" "num"}}</tr></thead>
//	…
//	{{pager .List "parameters"}}
//
// sortHeader and pager take the state (the page data's "List" field).

// ListState is the sort and page of one rendered list.
type ListState struct {
	// Sort is the current sort (ui.Sort).
	Sort Sort
	// List is the current page (ui.ListPage).
	List ListPage
	// Query holds the other query parameters of the page (filters), kept
	// by the header links and the pager.
	Query url.Values
	// sortable and labels are the sortable columns (key → label), for the
	// sort select shown on phones.
	sortable []string
	labels   map[string]string
}

// Columns gives the sortable columns of the list to its pager: the sort
// select shown on phones (the table header is hidden there) lists them.
//
//	st := ui.NewList(r, "name", keys, len(rows)).Columns("name", "Name", "modified", "Last modified")
func (st ListState) Columns(pairs ...string) ListState {
	st.sortable = nil
	st.labels = map[string]string{}
	for i := 0; i+1 < len(pairs); i += 2 {
		st.sortable = append(st.sortable, pairs[i])
		st.labels[pairs[i]] = pairs[i+1]
	}
	return st
}

// NewList reads the sort and page query of a list page. def is the default
// sort key, keys the sortable keys, total the number of rows.
func NewList(r *http.Request, def string, keys []string, total int) ListState {
	q := r.URL.Query()
	st := ListState{Sort: ParseSort(r, def, keys), List: ParsePage(r, total)}
	q.Del("sort")
	q.Del("offset")
	q.Del("pageSize")
	st.Query = q
	return st
}

// Sort is the parsed sort query of a list page: the column key and its
// direction.
type Sort struct {
	Key        string
	Descending bool
}

// ParseSort reads the sort query parameter (?sort=key or ?sort=-key). An
// unknown or absent key falls back to def, which must be one of keys.
func ParseSort(r *http.Request, def string, keys []string) Sort {
	s := Sort{Key: def}
	v := r.URL.Query().Get("sort")
	if v == "" {
		return s
	}
	if strings.HasPrefix(v, "-") {
		s.Descending = true
		v = v[1:]
	}
	for _, k := range keys {
		if k == v {
			s.Key = v
			return s
		}
	}
	return Sort{Key: def}
}

// String returns the sort as the query value (?sort=-name).
func (s Sort) String() string {
	if s.Descending {
		return "-" + s.Key
	}
	return s.Key
}

// SortKey is the comparison value of one row. Text is compared
// case-insensitively, Time as a timestamp (a zero time sorts last) and
// Number numerically. A column compares by its first non-zero field.
type SortKey struct {
	Text   string
	Time   int64
	Number float64
	// Tie is compared when every other field is equal, so rows that share a
	// value keep a stable, meaningful order (the row's name).
	Tie string
}

// SortBy sorts items by the sort, using key for the comparison value of
// each item. A descending sort reverses the comparison.
func SortBy[T any](items []T, s Sort, key func(T) SortKey) {
	sort.SliceStable(items, func(i, j int) bool {
		ai, aj := key(items[i]), key(items[j])
		// A missing date sorts last whatever the direction.
		if (ai.Time == 0) != (aj.Time == 0) {
			return aj.Time == 0
		}
		c := compareSortKeys(ai, aj)
		if s.Descending {
			return c > 0
		}
		return c < 0
	})
}

func compareSortKeys(a, b SortKey) int {
	// A zero time (no date yet) sorts last in either direction.
	if (a.Time == 0) != (b.Time == 0) {
		if a.Time == 0 {
			return 1
		}
		return -1
	}
	if a.Time != b.Time {
		if a.Time < b.Time {
			return -1
		}
		return 1
	}
	if a.Number != b.Number {
		if a.Number < b.Number {
			return -1
		}
		return 1
	}
	if c := strings.Compare(strings.ToLower(a.Text), strings.ToLower(b.Text)); c != 0 {
		return c
	}
	return strings.Compare(strings.ToLower(a.Tie), strings.ToLower(b.Tie))
}

// ListPage is the parsed paging query of a list page.
type ListPage struct {
	// Offset is the index of the first row shown.
	Offset int
	// Size is the number of rows per page.
	Size int
	// Total is the number of rows the list holds.
	Total int
}

// PageSizes are the page sizes a list page offers.
var PageSizes = []int{25, 50, 100, 250}

// DefaultPageSize is the page size of a list without a pageSize query.
const DefaultPageSize = 50

// ParsePage reads the offset and pageSize query parameters of a list of
// total rows. Unknown values fall back to the defaults; the offset is kept
// within the list.
func ParsePage(r *http.Request, total int) ListPage {
	p := ListPage{Size: DefaultPageSize, Total: total}
	if n, err := strconv.Atoi(r.URL.Query().Get("pageSize")); err == nil {
		for _, s := range PageSizes {
			if s == n {
				p.Size = s
			}
		}
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("offset")); err == nil && n > 0 {
		p.Offset = n
	}
	if p.Offset > total {
		p.Offset = total
	}
	return p
}

// PageSlice returns the rows of the page.
func PageSlice[T any](items []T, p ListPage) []T {
	if p.Offset >= len(items) {
		return nil
	}
	end := p.Offset + p.Size
	if end > len(items) {
		end = len(items)
	}
	return items[p.Offset:end]
}

// ---------------------------------------------------------------------------
// Template helpers
// ---------------------------------------------------------------------------

// listQuery builds the query of a header link or pager link: the page's
// other parameters plus the given overrides (name, value pairs; an empty
// value removes the parameter).
func (st ListState) listQuery(overrides ...string) string {
	q := url.Values{}
	for k, v := range st.Query {
		q[k] = v
	}
	for i := 0; i+1 < len(overrides); i += 2 {
		if overrides[i+1] == "" {
			q.Del(overrides[i])
		} else {
			q.Set(overrides[i], overrides[i+1])
		}
	}
	return "?" + q.Encode()
}

// sortHeader renders a sortable column header of the list state st (the
// page data's ui.ListState):
//
//	{{sortHeader .List "name" "Name"}}
//	{{sortHeader .List "modified" "Last modified" "num"}}
//
// key is the ?sort= value, label the column name and classes the extra
// classes of the <th> ("num" for a numeric column). The header links to the
// page sorted by the column (the active column reverses its direction) and
// the active column carries aria-sort.
func SortHeader(st ListState, key, label string, classes ...string) template.HTML {
	cls := ""
	if len(classes) > 0 && classes[0] != "" {
		cls = " " + classes[0]
	}
	active := st.Sort.Key == key
	next := Sort{Key: key}
	if active && !st.Sort.Descending {
		next.Descending = true
	}
	href := st.listQuery("sort", next.String())
	aria, arrow := "", ""
	if active {
		dir, icon := "ascending", "up"
		if st.Sort.Descending {
			dir, icon = "descending", "down"
		}
		aria = ` aria-sort="` + dir + `"`
		arrow = `<span class="sort-arrow" aria-hidden="true">` + string(Icon(icon)) + `</span>`
	}
	return template.HTML(`<th class="th-sort` + cls + `"` + aria + `><a class="sort-link" href="` +
		template.HTMLEscapeString(href) + `">` + template.HTMLEscapeString(label) + `</a>` + arrow + `</th>`)
}

// Pager renders the list controls of the list state st (the page data's
// ui.ListState): the rows shown, a page-size select and the previous/next
// links, plus a sort select that stands in for the table header on phones
// (where the header is hidden and the rows are stacked cards). noun is
// what the rows are, in the plural ("parameters"):
//
//	{{pager .List "parameters"}}
//
// A list that fits on the first page of the smallest size shows no pager,
// only the sort select on phones.
func Pager(st ListState, noun string) template.HTML {
	p := st.List
	// A page can hold more than one list: each pager labels its own select.
	id := "page-size-" + noun
	paged := p.Total > PageSizes[0] || p.Offset > 0
	var b strings.Builder
	b.WriteString(`<div class="oa-list-tools">`)
	if paged {
		b.WriteString(`<p class="oa-pager-status">`)
		if p.Offset >= p.Total {
			// A page past the end (rows deleted since the link was made).
			b.WriteString("No " + template.HTMLEscapeString(noun) + " on this page.")
		} else {
			to := min(p.Offset+p.Size, p.Total)
			b.WriteString(fmt.Sprintf("%d–%d of %d %s", p.Offset+1, to, p.Total, template.HTMLEscapeString(noun)))
		}
		b.WriteString(`</p><form method="GET" class="oa-page-size">`)
		for k, v := range st.Query {
			for _, s := range v {
				b.WriteString(`<input type="hidden" name="` + template.HTMLEscapeString(k) + `" value="` + template.HTMLEscapeString(s) + `">`)
			}
		}
		b.WriteString(`<label for="` + id + `">Per page</label><select id="` + id + `" name="pageSize" data-autosubmit-change>`)
		for _, s := range PageSizes {
			selected := ""
			if s == p.Size {
				selected = " selected"
			}
			b.WriteString(`<option value="` + strconv.Itoa(s) + `"` + selected + `>` + strconv.Itoa(s) + `</option>`)
		}
		b.WriteString(`</select></form>`)
	}
	// On phones the table header is hidden (stacked cards): the sort stays
	// reachable through this select.
	b.WriteString(`<form method="GET" class="oa-page-sort"><label for="` + id + `-sort">Sort by</label><select id="` + id + `-sort" name="sort" data-autosubmit-change>`)
	for _, k := range st.sortable {
		for _, o := range []Sort{{Key: k}, {Key: k, Descending: true}} {
			selected := ""
			if o == st.Sort {
				selected = " selected"
			}
			b.WriteString(`<option value="` + o.String() + `"` + selected + `>` + template.HTMLEscapeString(st.labels[k]) + `</option>`)
		}
	}
	b.WriteString(`</select></form>`)
	if paged {
		b.WriteString(`<div class="oa-page-nav">`)
		if p.Offset > 0 {
			prev := max(p.Offset-p.Size, 0)
			off := ""
			if prev > 0 {
				off = strconv.Itoa(prev)
			}
			b.WriteString(`<a class="btn btn-secondary btn-sm" href="` + template.HTMLEscapeString(st.listQuery("offset", off)) + `">Previous</a>`)
		}
		if p.Offset+p.Size < p.Total {
			b.WriteString(`<a class="btn btn-secondary btn-sm" href="` + template.HTMLEscapeString(st.listQuery("offset", strconv.Itoa(p.Offset+p.Size))) + `">Next</a>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)
	return template.HTML(b.String())
}
