package share

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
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

// pageFixture 是一条带大条目的线程：活动分支 a,b,c(2MiB),d,e,f，另有一条不在分支上的 8MiB 条目。
type pageFixture struct {
	st     *store.Store
	tid    string
	branch []int64
	size   map[int64]int
}

func newPageFixture(t *testing.T) pageFixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	f := pageFixture{st: st, tid: "T-page", size: map[int64]int{}}
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{Kind: "work", ID: f.tid, TitleSource: "auto", State: "idle", SessionDir: "/home/user/.oryn/threads/" + f.tid}))
	add := func(id, text string, onBranch bool) {
		b, err := json.Marshal(map[string]any{"type": "message", "id": id,
			"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}})
		require.NoError(t, err)
		seq, err := st.Q.UpsertEntry(ctx, db.UpsertEntryParams{ThreadID: f.tid, File: "s1.jsonl", EntryID: id, Type: "message", Payload: b})
		require.NoError(t, err)
		f.size[seq] = len(b)
		if onBranch {
			f.branch = append(f.branch, seq)
		}
	}
	add("a", strings.Repeat("a", 300<<10), true)
	add("b", strings.Repeat("b", 300<<10), true)
	add("off", strings.Repeat("x", 8<<20), false) // 不在活动分支上的大条目：不得读正文
	add("c", strings.Repeat("c", 2<<20), true)    // 单条超过页预算：独占一页
	add("d", strings.Repeat("d", 300<<10), true)
	add("e", strings.Repeat("e", 100<<10), true)
	add("f", strings.Repeat("f", 100<<10), true)
	return f
}

func (f pageFixture) scope(reads *readBudget) *scope {
	return &scope{thread: db.Thread{ID: f.tid}, sorted: f.branch, until: f.branch[len(f.branch)-1] + 10, reads: reads}
}

// 字节准入在读正文之前：每次读正文的请求合计不超过页预算（单条超预算的条目独占一次），
// 不读不在活动分支上的行，多页读完时每条正文恰好读一次（不先读出再丢弃、下一页重读）。
func TestPageAdmitsBytesBeforeReadingPayloads(t *testing.T) {
	ctx := context.Background()
	f := newPageFixture(t)
	const budget = 512 << 10
	spy := &payloadSpy{DBTX: f.st.DB}
	q := db.New(spy)
	sc := f.scope(nil)

	var got []int64
	after := int64(0)
	for range 20 {
		es, more, release, err := sc.page(ctx, q, after, sc.until, 500, budget)
		require.NoError(t, err)
		total := 0
		for _, e := range es {
			got = append(got, e.Seq)
			total += len(e.Payload)
		}
		release()
		assert.True(t, len(es) == 1 || total <= budget, "一页合计不超过预算，除非是单条超预算的条目")
		if !more {
			break
		}
		require.NotEmpty(t, es)
		after = es[len(es)-1].Seq
	}
	assert.Equal(t, f.branch, got, "按序、不重不漏")

	var read []int64
	for _, seqs := range spy.reads {
		bytes := 0
		for _, s := range seqs {
			bytes += f.size[s]
		}
		assert.True(t, len(seqs) == 1 || bytes <= budget, "一次读正文的请求合计不超过预算：%v", seqs)
		read = append(read, seqs...)
	}
	assert.Equal(t, f.branch, read, "每条活动分支条目的正文恰好读一次，不读分支外的行")
}

// 全局读取预算：多条合计不超过总量（只有单条超大条目可独占全部额度）；额度被占满时有限等待后返回 share_busy，
// 不读正文、不持有额度；每页归还后额度完整恢复。
func TestPageGlobalReadBudget(t *testing.T) {
	ctx := context.Background()
	f := newPageFixture(t)
	const limit = 1 << 20
	reads := newReadBudget(limit, 50*time.Millisecond)
	spy := &payloadSpy{DBTX: f.st.DB}
	q := db.New(spy)
	sc := f.scope(reads)

	// 页预算 4MiB 但全局只有 1MiB：a、b 之后的 c（2MiB）不进这一页
	es1, more, rel1, err := sc.page(ctx, q, 0, sc.until, 500, 4<<20)
	require.NoError(t, err)
	require.True(t, more)
	assert.Equal(t, f.branch[:2], seqsOf(es1))

	// 第一页还没归还：c 独占全部额度，等不到就 share_busy，且没读正文
	readsBefore := len(spy.reads)
	_, _, _, err = sc.page(ctx, q, es1[len(es1)-1].Seq, sc.until, 500, 4<<20)
	require.ErrorIs(t, err, errReadBusy)
	assert.Len(t, spy.reads, readsBefore, "等不到额度时不读正文")

	rel1()
	es2, _, rel2, err := sc.page(ctx, q, es1[len(es1)-1].Seq, sc.until, 500, 4<<20)
	require.NoError(t, err)
	assert.Equal(t, f.branch[2:3], seqsOf(es2), "单条超过全局总量时独占全部额度后仍可读")
	rel2()
	rel2() // 重复归还无副作用

	release, ok := reads.tryAcquire(limit)
	require.True(t, ok, "全部归还后额度完整恢复")
	release()
}

// 快照里被改写的条目排在前面、因字节截页单独成批且全被 accept 拒掉时，不得返回空页 + hasMore
// （前端会以为到底而停止翻页）：继续向后扫，直到取到有效条目或范围结束；途中额度逐批归还。
func TestPageSkipsRejectedBatchesInsteadOfEmptyPage(t *testing.T) {
	ctx := context.Background()
	f := newPageFixture(t)
	rows, err := f.st.Q.ListEntriesBySeqs(ctx, db.ListEntriesBySeqsParams{ThreadID: f.tid, Seqs: f.branch})
	require.NoError(t, err)
	reads := newReadBudget(4<<20, 50*time.Millisecond)
	sc := f.scope(reads)
	sc.digest = map[int64][]byte{}
	for _, r := range rows {
		sum := sha256.Sum256(r.Payload)
		sc.digest[r.Seq] = sum[:]
	}
	// a、b 在快照创建后被改写：摘要不符
	sc.digest[f.branch[0]] = make([]byte, sha256.Size)
	sc.digest[f.branch[1]] = make([]byte, sha256.Size)

	var got []int64
	after := int64(0)
	for range 20 {
		es, more, release, err := sc.page(ctx, f.st.Q, after, sc.until, 500, 512<<10)
		require.NoError(t, err)
		release()
		got = append(got, seqsOf(es)...)
		if !more {
			break
		}
		require.NotEmpty(t, es, "范围未结束时不返回空页")
		after = es[len(es)-1].Seq
	}
	assert.Equal(t, f.branch[2:], got, "被改写的条目消失，其后的有效条目一条不漏")

	release, ok := reads.tryAcquire(4 << 20)
	require.True(t, ok, "被拒批次的额度已归还")
	release()
}

func seqsOf(es []transcript.Entry) []int64 {
	out := make([]int64, len(es))
	for i, e := range es {
		out[i] = e.Seq
	}
	return out
}
