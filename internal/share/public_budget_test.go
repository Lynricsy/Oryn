package share_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/share"
)

// 匿名分页按字节截页：大条目时一页远不到 limit 条，hasMore 指引继续翻，翻完拿到全部且不重不漏。
func TestPublicEntriesPageByteBudget(t *testing.T) {
	e := newEnv(t)
	e.thread(tid, "big", nil)
	big := strings.Repeat("y", 1<<20)
	parent := ""
	for i := range 10 {
		id := "e" + string(rune('a'+i))
		e.add(tid, "s1.jsonl", id, parent, "message", msg("assistant", big))
		parent = id
	}
	e.leaf(tid, parent)
	sh, err := e.svc.Create(e.ctx, tid, share.CreateParams{Mode: apigen.ShareModeLive})
	require.NoError(t, err)

	page, err := e.svc.PublicEntries(e.ctx, sh.Slug, 0, 500)
	require.NoError(t, err)
	assert.True(t, page.HasMore)
	assert.Less(t, len(page.Entries), 10, "按字节截页")
	assert.NotEmpty(t, page.Entries)
	all := e.allEntries(sh.Slug, 500)
	assert.Len(t, all, 10)
}

// HEAD 只回响应头，不渲染正文。
func TestMarkdownHead(t *testing.T) {
	e := newEnv(t)
	e.branchy()
	sh, err := e.svc.Create(e.ctx, tid, share.CreateParams{Mode: apigen.ShareModeLive})
	require.NoError(t, err)
	rec := do(t, e.svc.PageHandler(spa()), http.MethodHead, "/s/"+sh.Slug+".md")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "text/markdown; charset=utf-8", rec.Header().Get("Content-Type"))
	assert.Zero(t, rec.Body.Len())
}
