package tests

import (
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

type row struct {
	Name   string
	Count  int
	Stamps int64
}

func rows() []row {
	return []row{{Name: "b", Count: 2, Stamps: 10}, {Name: "A", Count: 0, Stamps: 0}, {Name: "c", Count: 1, Stamps: 20}}
}

func TestParseSortFallsBackToDefaultOnUnknownKey(t *testing.T) {
	keys := []string{"name", "count"}

	assert.Equal(t, ui.Sort{Key: "name"}, ui.ParseSort(httptest.NewRequest("GET", "/", nil), "name", keys), "no sort")
	assert.Equal(t, ui.Sort{Key: "count", Descending: true}, ui.ParseSort(httptest.NewRequest("GET", "/?sort=-count", nil), "name", keys))
	assert.Equal(t, ui.Sort{Key: "name"}, ui.ParseSort(httptest.NewRequest("GET", "/?sort=nope", nil), "name", keys), "unknown key")
}

func TestSortByOrdersTextNumbersAndTimes(t *testing.T) {
	items := rows()

	ui.SortBy(items, ui.Sort{Key: "name"}, func(r row) ui.SortKey { return ui.SortKey{Text: r.Name} })
	assert.Equal(t, []string{"A", "b", "c"}, names(items), "text is case-insensitive")

	ui.SortBy(items, ui.Sort{Key: "count", Descending: true}, func(r row) ui.SortKey { return ui.SortKey{Number: float64(r.Count)} })
	assert.Equal(t, []string{"b", "c", "A"}, names(items), "numbers sort numerically, descending")

	ui.SortBy(items, ui.Sort{Key: "stamps"}, func(r row) ui.SortKey { return ui.SortKey{Time: r.Stamps} })
	assert.Equal(t, []string{"b", "c", "A"}, names(items), "a zero time sorts last")

	ui.SortBy(items, ui.Sort{Key: "stamps", Descending: true}, func(r row) ui.SortKey { return ui.SortKey{Time: r.Stamps} })
	assert.Equal(t, []string{"c", "b", "A"}, names(items), "a zero time still sorts last when descending")
}

func TestSortByTieBreaksOnEqualValues(t *testing.T) {
	items := []row{{Name: "z", Count: 1}, {Name: "a", Count: 1}, {Name: "m", Count: 0}}

	ui.SortBy(items, ui.Sort{Key: "count"}, func(r row) ui.SortKey { return ui.SortKey{Number: float64(r.Count), Tie: r.Name} })
	assert.Equal(t, []string{"m", "a", "z"}, names(items), "equal values keep a stable order by the tie-breaker")
}

func TestParsePageKeepsOffsetInsideList(t *testing.T) {
	p := ui.ParsePage(httptest.NewRequest("GET", "/?offset=5&pageSize=25", nil), 12)
	assert.Equal(t, ui.ListPage{Offset: 5, Size: 25, Total: 12}, p)

	p = ui.ParsePage(httptest.NewRequest("GET", "/?offset=99&pageSize=7", nil), 12)
	assert.Equal(t, ui.ListPage{Offset: 12, Size: ui.DefaultPageSize, Total: 12}, p, "an offset past the end and an unoffered size fall back")

	p = ui.ParsePage(httptest.NewRequest("GET", "/", nil), 12)
	assert.Equal(t, ui.DefaultPageSize, p.Size, "default page size")
}

func TestPageSliceReturnsTheRowsOfThePage(t *testing.T) {
	items := rows()
	assert.Len(t, ui.PageSlice(items, ui.ListPage{Size: 2, Total: 3}), 2)
	assert.Len(t, ui.PageSlice(items, ui.ListPage{Offset: 2, Size: 2, Total: 3}), 1)
	assert.Empty(t, ui.PageSlice(items, ui.ListPage{Offset: 9, Size: 2, Total: 3}), "an offset past the end gives no rows")
}

func TestSortHeaderLinksAndAnnouncesDirection(t *testing.T) {
	st := ui.NewList(httptest.NewRequest("GET", "/?q=x&sort=-name", nil), "name", []string{"name", "count"}, 3)

	header := string(ui.SortHeader(st, "name", "Name"))
	assert.Contains(t, header, `aria-sort="descending"`, "the active column announces its direction")
	assert.Contains(t, header, `href="?q=x&amp;sort=name"`, "the link reverses the direction and keeps the filter")

	header = string(ui.SortHeader(st, "count", "Count", "num"))
	assert.Contains(t, header, `class="th-sort num"`, "extra classes go on the th")
	assert.NotContains(t, header, "aria-sort", "an inactive column has no aria-sort")
	assert.Contains(t, header, `href="?q=x&amp;sort=count"`)
}

func TestPagerShowsRowsAndKeepsFilters(t *testing.T) {
	st := ui.NewList(httptest.NewRequest("GET", "/?q=x&offset=25", nil), "name", []string{"name"}, 60).
		Columns("name", "Name")

	pager := string(ui.Pager(st, "parameters"))
	assert.Contains(t, pager, "26–60 of 60 parameters", "the rows shown")
	assert.Contains(t, pager, `name="q" value="x"`, "the filter is kept by the page-size form")
	assert.Contains(t, pager, `id="page-size-parameters"`, "the select is labelled with a unique id")
	assert.Contains(t, pager, `>Previous</a>`, "a previous page exists")
	assert.NotContains(t, pager, `>Next</a>`, "the last page has no next link")
	assert.Contains(t, pager, `id="page-size-parameters-sort"`, "the sort select of phones")
}

func TestPagerIsHiddenWhenTheListFitsOnePage(t *testing.T) {
	st := ui.NewList(httptest.NewRequest("GET", "/", nil), "name", []string{"name"}, 10).Columns("name", "Name")
	pager := string(ui.Pager(st, "parameters"))
	assert.NotContains(t, pager, "oa-pager-status", "no rows shown for a short list")
	assert.NotContains(t, pager, "oa-page-size", "no page-size select for a short list")
	// Phones hide the table header: the sort select stays, whatever the size.
	assert.Contains(t, pager, `class="oa-page-sort"`, "the sort select of a short list")
	assert.Contains(t, pager, `<option value="name" selected>Name</option>`, "the current sort is selected")

	st = ui.NewList(httptest.NewRequest("GET", "/?offset=25", nil), "name", []string{"name"}, 10)
	assert.Contains(t, string(ui.Pager(st, "parameters")), "No parameters on this page.", "a pager past the end says so")
}

func names(items []row) []string {
	out := make([]string, len(items))
	for i, r := range items {
		out[i] = r.Name
	}
	return out
}
