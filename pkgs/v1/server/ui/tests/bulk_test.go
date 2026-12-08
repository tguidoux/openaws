package tests

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

func TestSelectCellRendersHeaderAndRow(t *testing.T) {
	header := string(ui.SelectCell("", ""))
	assert.Contains(t, header, `data-select-all`)
	assert.Contains(t, header, `<th class="select-cell" scope="col">`, "the header cell is a th")

	row := string(ui.SelectCell(`a"b`, `user <alice>`))
	assert.Contains(t, row, `name="ids" value="a&#34;b"`, "the id is escaped")
	assert.Contains(t, row, `aria-label="Select user &lt;alice&gt;"`, "the label is escaped")
	assert.Contains(t, row, `<td class="select-cell">`, "a row cell is a td")
}

func TestBulkBarRendersOneSubmitButtonPerAction(t *testing.T) {
	html := string(ui.BulkBar("users",
		ui.BulkAction{Value: "delete", Label: "Delete", Confirm: "Delete the selected users?", Danger: true},
		ui.BulkAction{Value: "enable", Label: "Enable"},
	))
	assert.Contains(t, html, `data-bulk-bar hidden`, "hidden until rows are selected")
	assert.Contains(t, html, `data-bulk-count aria-live="polite"`)
	assert.Contains(t, html, `<span class="bulk-noun">users</span>`)
	assert.Contains(t, html, `<button type="submit" name="action" value="delete" class="btn btn-sm btn-danger" data-confirm="Delete the selected users?">Delete</button>`)
	assert.Contains(t, html, `<button type="submit" name="action" value="enable" class="btn btn-sm btn-secondary">Enable</button>`)
}

func TestBulkBarEscapesItsContent(t *testing.T) {
	html := string(ui.BulkBar("<b>item</b>", ui.BulkAction{Value: `a"b`, Label: `<script>`}))
	assert.NotContains(t, html, "<b>item</b>")
	assert.NotContains(t, html, "<script>")
	assert.Contains(t, html, `value="a&#34;b"`)
}

func TestParseBulkReadsActionAndUniqueIDs(t *testing.T) {
	form := url.Values{"action": {"delete"}, "ids": {"a", "b", "a", "", "c"}}
	r, err := http.NewRequest(http.MethodPost, "/users/bulk", strings.NewReader(form.Encode()))
	require.NoError(t, err)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	require.NoError(t, r.ParseForm())

	sel, err := ui.ParseBulk(r)
	require.NoError(t, err)
	assert.Equal(t, "delete", sel.Action)
	assert.Equal(t, []string{"a", "b", "c"}, sel.IDs, "duplicates and blanks are dropped")
}

func TestParseBulkRejectsIncompleteForms(t *testing.T) {
	post := func(form url.Values) error {
		r, err := http.NewRequest(http.MethodPost, "/x", strings.NewReader(form.Encode()))
		require.NoError(t, err)
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		require.NoError(t, r.ParseForm())
		_, err = ui.ParseBulk(r)
		return err
	}
	assert.EqualError(t, post(url.Values{"ids": {"a"}}), "choose an action to apply")
	assert.EqualError(t, post(url.Values{"action": {"delete"}}), "select at least one row")
}
