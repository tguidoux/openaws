package ui

import (
	"fmt"
	"html/template"
	"strings"
)

// MiddleEllipsis shortens s to at most max runes by replacing its middle with
// "…", keeping the start and the end, which carry the meaning of IDs, paths and
// container names (/kubepods.slice/…/cri-containerd-1f2e….scope). s is
// returned unchanged when it fits or when max is too small to keep both ends.
func MiddleEllipsis(s string, max int) string {
	r := []rune(s)
	if len(r) <= max || max < 3 {
		return s
	}
	keep := max - 1
	head := (keep + 1) / 2
	tail := keep - head
	return string(r[:head]) + "…" + string(r[len(r)-tail:])
}

// CopyCell renders a long single-line value (ID, ARN, digest, key, URL) for a
// table cell: truncated with an ellipsis, the full value in its title, and a
// copy button. An optional width in characters overrides the default 32ch:
//
//	<td data-label="ARN">{{copyCell .Arn}}</td>
//	<td data-label="Digest">{{copyCell .ImageDigest 24}}</td>
func CopyCell(value string, width ...int) template.HTML {
	return copyCell("", value, width)
}

// CopyLink is CopyCell with the value as a link to href:
//
//	<td data-label="Digest">{{copyLink (printf "/images/%s" .Digest) .Digest 24}}</td>
func CopyLink(href, value string, width ...int) template.HTML {
	return copyCell(href, value, width)
}

func copyCell(href, value string, width []int) template.HTML {
	if value == "" {
		return ""
	}
	v := template.HTMLEscapeString(value)
	attrs := ` class="cell-truncate mono" title="` + v + `"`
	if len(width) > 0 && width[0] > 0 {
		attrs += fmt.Sprintf(` style="--cell-max: %dch"`, width[0])
	}
	var b strings.Builder
	b.WriteString(`<span class="cell-value">`)
	if href != "" {
		b.WriteString(`<a href="` + template.HTMLEscapeString(href) + `"` + attrs + `>` + v + `</a>`)
	} else {
		b.WriteString(`<span` + attrs + `>` + v + `</span>`)
	}
	b.WriteString(`<button type="button" class="cell-copy" data-copy-value="` + v + `" title="Copy" aria-label="Copy ` + v + `">`)
	b.WriteString(`<span class="cell-copy-idle">` + string(Icon("copy")) + `</span><span class="cell-copy-done">` + string(Icon("check")) + `</span>`)
	b.WriteString(`</button></span>`)
	return template.HTML(b.String())
}
