package share

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// payloadSpy 记录每次读条目正文的查询请求了哪些 seq（只读长度的查询不算）。
type payloadSpy struct {
	db.DBTX
	mu    sync.Mutex
	reads [][]int64
}

func (p *payloadSpy) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, "FROM entries") && !strings.Contains(query, "length(payload)") {
		var seqs []int64
		for _, a := range args {
			if n, ok := a.(int64); ok {
				seqs = append(seqs, n)
			}
		}
		p.mu.Lock()
		p.reads = append(p.reads, seqs)
		p.mu.Unlock()
	}
	return p.DBTX.QueryContext(ctx, query, args...)
}

// 字节准入在读正文之前：每次读正文的请求合计不超过页预算（单条超预算的条目独占一次），
// 不读不在活动分支上的行，多页读完时每条正文恰好读一次（不先读出再丢弃、下一页重读）。
func TestPageAdmitsBytesBeforeReadingPayloads(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	const tid = "T-page"
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: tid, TitleSource: "auto", State: "idle", SessionDir: "/home/user/.oryn/threads/" + tid}))

	const budget = 512 << 10
	size := map[int64]int{}
	var branch []int64
	add := func(id, text string, onBranch bool) {
		b, err := json.Marshal(map[string]any{"type": "message", "id": id,
			"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}})
		require.NoError(t, err)
		seq, err := st.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: tid, File: "s1.jsonl", EntryID: id, Type: "message", Payload: b})
		require.NoError(t, err)
		size[seq] = len(b)
		if onBranch {
			branch = append(branch, seq)
		}
	}
	add("a", strings.Repeat("a", 300<<10), true)
	add("b", strings.Repeat("b", 300<<10), true)
	add("off", strings.Repeat("x", 8<<20), false) // 不在活动分支上的大条目：不得读正文
	add("c", strings.Repeat("c", 2<<20), true)    // 单条超过页预算：独占一页
	add("d", strings.Repeat("d", 300<<10), true)
	add("e", strings.Repeat("e", 100<<10), true)
	add("f", strings.Repeat("f", 100<<10), true)

	spy := &payloadSpy{DBTX: st.DB}
	q := db.New(spy)
	sc := &scope{thread: db.Thread{ID: tid}, sorted: branch, until: branch[len(branch)-1] + 10}

	var got []int64
	after := int64(0)
	for range 20 {
		es, more, err := sc.page(ctx, q, after, sc.until, 500, budget)
		require.NoError(t, err)
		total := 0
		for _, e := range es {
			got = append(got, e.Seq)
			total += len(e.Payload)
		}
		assert.True(t, len(es) == 1 || total <= budget, "一页合计不超过预算，除非是单条超预算的条目")
		if !more {
			break
		}
		require.NotEmpty(t, es)
		after = es[len(es)-1].Seq
	}
	assert.Equal(t, branch, got, "按序、不重不漏")

	var read []int64
	for _, seqs := range spy.reads {
		bytes := 0
		for _, s := range seqs {
			bytes += size[s]
		}
		assert.True(t, len(seqs) == 1 || bytes <= budget, "一次读正文的请求合计不超过预算：%v", seqs)
		read = append(read, seqs...)
	}
	assert.Equal(t, branch, read, "每条活动分支条目的正文恰好读一次，不读分支外的行")
}
