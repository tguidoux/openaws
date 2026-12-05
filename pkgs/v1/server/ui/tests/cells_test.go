package tests

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/tguidoux/openaws/pkgs/v1/server/ui"
)

func TestMiddleEllipsisKeepsBothEnds(t *testing.T) {
	id := "/kubepods.slice/kubepods-burstable.slice/kubepods-burstable-pod1234/cri-containerd-" + strings.Repeat("ab", 32) + ".scope"
	short := ui.MiddleEllipsis(id, 32)
	assert.Equal(t, 32, len([]rune(short)))
	assert.True(t, strings.HasPrefix(short, "/kubepods.slice/"), short)
	assert.True(t, strings.HasSuffix(short, "abab.scope"), short)
	assert.Contains(t, short, "…")
}

func TestMiddleEllipsisLeavesShortValues(t *testing.T) {
	assert.Equal(t, "web-1", ui.MiddleEllipsis("web-1", 32))
	assert.Equal(t, "exactly-ten", ui.MiddleEllipsis("exactly-ten", 11))
	assert.Equal(t, "abcdef", ui.MiddleEllipsis("abcdef", 2), "too small to keep both ends")
	assert.Equal(t, "é…ü", ui.MiddleEllipsis("éèêëü", 3), "counts runes, not bytes")
}

func TestCopyCellTruncatesWithTitleAndCopyButton(t *testing.T) {
	arn := `arn:aws:iam::123456789012:role/<very>"long"-role`
	html := string(ui.CopyCell(arn, 24))
	escaped := "arn:aws:iam::123456789012:role/&lt;very&gt;&#34;long&#34;-role"
	assert.Contains(t, html, `class="cell-truncate mono" title="`+escaped+`" style="--cell-max: 24ch"`)
	assert.Contains(t, html, `data-copy-value="`+escaped+`"`)
	assert.NotContains(t, html, "<very>", "the value is escaped")
	assert.Empty(t, string(ui.CopyCell("")))
	assert.NotContains(t, string(ui.CopyCell("id")), "--cell-max", "default width comes from the stylesheet")
}

func TestCopyLinkLinksTheValue(t *testing.T) {
	html := string(ui.CopyLink("/repos/app/images/sha256:abc?x=1&y=2", "sha256:abc"))
	assert.Contains(t, html, `<a href="/repos/app/images/sha256:abc?x=1&amp;y=2" class="cell-truncate mono" title="sha256:abc">sha256:abc</a>`)
	assert.Contains(t, html, `class="cell-copy"`)
}
