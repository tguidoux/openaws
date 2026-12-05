package ui

import (
	"net/url"
	"strings"

	"github.com/tguidoux/openaws/pkgs/v1/cloudwatch/model"
	sharedui "github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

const (
	// DimensionValueMax is the longest dimension value a chip shows; longer
	// values (Kubernetes cgroup ids, image digests) keep their start and end.
	DimensionValueMax = 32
	// DimensionChipsVisible is how many chips a series shows before "+N more".
	DimensionChipsVisible = 6
)

// DimensionChip is one dimension rendered as a key=value chip.
type DimensionChip struct {
	Name  string
	Value string
	// Short is Value with a middle ellipsis when it is longer than DimensionValueMax.
	Short string
	// Href filters the namespace page on this dimension.
	Href string
}

// Text is the full name=value of the chip (title and filter term).
func (c DimensionChip) Text() string { return c.Name + "=" + c.Value }

// DimensionChips are the chips of a series: the first DimensionChipsVisible
// and the rest, behind a "+N more" toggle.
type DimensionChips struct {
	Visible []DimensionChip
	Hidden  []DimensionChip
}

// NewDimensionChips builds the chips of dims. Each chip links to the
// namespace page of ns (in account) filtered on the chip, added to filter.
func NewDimensionChips(dims []model.Dimension, account, ns, filter string) DimensionChips {
	var out DimensionChips
	for i, d := range dims {
		c := DimensionChip{Name: d.Name, Value: d.Value, Short: sharedui.MiddleEllipsis(d.Value, DimensionValueMax)}
		c.Href = namespaceFilterURL(account, ns, strings.TrimSpace(filter+" "+c.Text()))
		if i < DimensionChipsVisible {
			out.Visible = append(out.Visible, c)
		} else {
			out.Hidden = append(out.Hidden, c)
		}
	}
	return out
}

func namespaceFilterURL(account, ns, q string) string {
	v := url.Values{}
	v.Set("account", account)
	if q != "" {
		v.Set("q", q)
	}
	return "/namespaces/" + url.PathEscape(ns) + "?" + v.Encode()
}

// matchesFilter reports whether every whitespace-separated term of filter is
// in the series' metric name or name=value dimensions (case-insensitive).
func matchesFilter(metricName string, dims []model.Dimension, filter string) bool {
	hay := strings.ToLower(metricName + " " + dimString(dims))
	for _, term := range strings.Fields(strings.ToLower(filter)) {
		if !strings.Contains(hay, term) {
			return false
		}
	}
	return true
}

// dimChipsTemplate renders a DimensionChips value: wrapping key=value chips,
// each a link adding it to the namespace filter, the full value in its title.
const dimChipsTemplate = `{{define "dimChips"}}{{if .Visible}}<div class="dim-chips">` +
	`{{range .Visible}}{{template "dimChip" .}}{{end}}` +
	`{{if .Hidden}}<details class="dim-more"><summary>+{{len .Hidden}} more</summary>` +
	`<div class="dim-chips">{{range .Hidden}}{{template "dimChip" .}}{{end}}</div></details>{{end}}` +
	`</div>{{end}}{{end}}` +
	`{{define "dimChip"}}<a class="dim-chip" href="{{.Href}}" title="{{.Text}} (add to the filter)"><span class="dim-k">{{.Name}}=</span>{{.Short}}</a>{{end}}`
