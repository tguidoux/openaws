package ui

import (
	"fmt"
	"html/template"
	"net/http"
	"strings"
)

// Bulk actions: select rows of a table and apply one action to all of them.
//
// A list page wraps its table and its action bar in one POST form marked
// data-bulk, gives every row a checkbox rendered by SelectCell and puts one
// submit button per action in the bar rendered by BulkBar:
//
//	<form method="POST" action="/users/bulk" data-bulk data-bulk-name="users">
//	{{bulkBar (list "users") (bulkAction "delete" "Delete" true) (bulkAction "disable" "Disable" false)}}
//	<div class="table-wrap"><table class="table">
//	<thead><tr>{{selectCell ""}}<th>Name</th>…</tr></thead>
//	<tbody>{{range .Items}}<tr>{{selectCell .Id}}<td>…</td></tr>{{end}}</tbody>
//	</table></div>
//	</form>
//
// The form posts the selected ids as "ids" and the action as "action", so it
// works without JavaScript. static/app.js adds select all, shift-click
// ranges, a live count, actions enabled only while something is selected,
// and keeps the selection when the page refreshes in place.
//
// data-bulk-name identifies the list in the browser (the selection is
// remembered per list while the page is open); it must be unique on a page
// that shows several selectable tables.

// BulkAction is one action of a BulkBar.
type BulkAction struct {
	// Value is posted as "action".
	Value string
	// Label is shown on the button.
	Label string
	// Confirm, when set, asks the user to confirm before submitting.
	Confirm string
	// Danger styles the button for a destructive action.
	Danger bool
}

// BulkBar renders the actions applied to the selected rows. noun is what
// the rows are, in the plural ("users", "policies"): the bar reads
// "3 users". It is hidden until rows are selected (JavaScript); without
// JavaScript the buttons are always shown and submit the selected rows.
func BulkBar(noun string, actions ...BulkAction) template.HTML {
	var b strings.Builder
	b.WriteString(`<div class="bulk-bar" data-bulk-bar hidden>`)
	b.WriteString(`<span class="bulk-count" data-bulk-count aria-live="polite"></span>`)
	b.WriteString(`<span class="bulk-noun">` + template.HTMLEscapeString(strings.TrimSpace(noun)) + `</span>`)
	b.WriteString(`<span class="bulk-actions">`)
	for _, a := range actions {
		attrs := ` class="btn btn-sm` + map[bool]string{true: " btn-danger", false: " btn-secondary"}[a.Danger] + `"`
		if a.Confirm != "" {
			attrs += ` data-confirm="` + template.HTMLEscapeString(a.Confirm) + `"`
		}
		b.WriteString(`<button type="submit" name="action" value="` + template.HTMLEscapeString(a.Value) + `"` + attrs + `>` +
			template.HTMLEscapeString(a.Label) + `</button>`)
	}
	b.WriteString(`</span></div>`)
	return template.HTML(b.String())
}

// SelectCell renders the checkbox of a table row:
//
//	{{selectCell .Id (printf "user %s" .Name)}}
//
// label names the row for screen readers ("Select user alice"); it is
// optional. Called without an id it renders the header cell that selects or
// clears every row:
//
//	<thead><tr>{{selectCell ""}}<th>Name</th>…
func SelectCell(id string, label ...string) template.HTML {
	if id == "" {
		return template.HTML(`<th class="select-cell" scope="col"><input type="checkbox" data-select-all aria-label="Select all rows"></th>`)
	}
	v := template.HTMLEscapeString(id)
	aria := "Select row"
	if len(label) > 0 && label[0] != "" {
		aria = "Select " + label[0]
	}
	return template.HTML(`<td class="select-cell"><input type="checkbox" name="ids" value="` + v + `" data-select-row aria-label="` +
		template.HTMLEscapeString(aria) + `"></td>`)
}

// SelectCellForm is SelectCell for a row that cannot sit inside its bulk
// form (a table whose rows hold forms of their own, which must not be
// nested). formID is the id of the bulk form the checkbox belongs to:
//
//	<form method="POST" action="/instances/bulk" id="bulk-instances" data-bulk …>
//	{{bulkBar …}}
//	</form>
//	<table>…{{selectCellForm "bulk-instances" .Id (printf "instance %s" .Id)}}…</table>
func SelectCellForm(formID, id, label string) template.HTML {
	cell := string(SelectCell(id, label))
	// Associate the checkbox with the form that submits it (and, for the
	// header, whose rows it selects).
	return template.HTML(strings.Replace(cell, `<input type="checkbox" `, `<input type="checkbox" form="`+template.HTMLEscapeString(formID)+`" `, 1))
}

// BulkSelection is the parsed content of a bulk form: the chosen action and
// the selected ids, without duplicates or blanks.
type BulkSelection struct {
	Action string
	IDs    []string
}

// ParseBulk reads a bulk form (action and ids). It rejects a form with no
// action or no selected row with a message suitable for a flash.
func ParseBulk(r *http.Request) (BulkSelection, error) {
	sel := BulkSelection{Action: r.FormValue("action")}
	seen := map[string]bool{}
	for _, id := range r.Form["ids"] {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		sel.IDs = append(sel.IDs, id)
	}
	if sel.Action == "" {
		return sel, fmt.Errorf("choose an action to apply")
	}
	if len(sel.IDs) == 0 {
		return sel, fmt.Errorf("select at least one row")
	}
	return sel, nil
}
