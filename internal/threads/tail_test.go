package threads

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// seedEntries 直接在库里建一个无 orb 的线程与 n 条条目（seq 1..n）。
func (f *fixture) seedEntries(id string, n int) {
	f.t.Helper()
	require.NoError(f.t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: "work", ID: id, Title: "seeded", TitleSource: "auto", State: "idle", SessionDir: "/x", CreatedAt: 1, UpdatedAt: 1}))
	for i := range n {
		_, err := f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: id, File: "s.jsonl", EntryID: fmt.Sprintf("e%04d", i), Type: "message", Payload: []byte(`{"type":"message"}`)})
		require.NoError(f.t, err)
	}
}

// M19：向前翻页按 seq 升序返回、翻到头 hasMore=false；TailStart 给出最后 n 条之前的 seq。
func TestEntriesBeforeAndTailStart(t *testing.T) {
	f := newFixture(t, Config{})
	f.seedEntries("T-tail", 1000)

	start, err := f.s.TailStart(f.ctx, "T-tail", 100)
	require.NoError(t, err)
	assert.EqualValues(t, 900, start)
	start, err = f.s.TailStart(f.ctx, "T-tail", 2000)
	require.NoError(t, err)
	assert.EqualValues(t, 0, start, "不足 n 条不开窗")

	before := int64(901)
	next := int64(900)
	pages := 0
	for {
		page, err := f.s.EntriesBefore(f.ctx, "T-tail", before, 500)
		require.NoError(t, err)
		require.NotEmpty(t, page.Entries)
		assert.EqualValues(t, 1000, page.LastSeq)
		for i := len(page.Entries) - 1; i >= 0; i-- {
			require.Equal(t, next, page.Entries[i].Seq, "页内升序、页间无缺口")
			next--
		}
		pages++
		before = page.Entries[0].Seq
		if !page.HasMore {
			break
		}
	}
	assert.Equal(t, 2, pages)
	assert.EqualValues(t, 0, next)

	page, err := f.s.EntriesBefore(f.ctx, "T-tail", 1, 500)
	require.NoError(t, err)
	assert.Empty(t, page.Entries)
	assert.False(t, page.HasMore)

	_, err = f.s.EntriesBefore(f.ctx, "T-missing", 10, 0)
	assert.ErrorIs(t, err, ErrNotFound)
}

// reset 后 seq 两端和页内都可能有空洞；末页恰好满时不能用 last_seq 或条数猜 hasMore。
func TestEntryPagesWithSeqGaps(t *testing.T) {
	f := newFixture(t, Config{})
	const id = "T-sparse"
	f.seedEntries(id, 10)
	_, err := f.st.DB.ExecContext(f.ctx, `DELETE FROM entries WHERE thread_id = ? AND seq NOT IN (3, 5, 8)`, id)
	require.NoError(t, err)
	for i, want := range []int64{7, 4, 2, 0} {
		n := i + 1
		start, err := f.s.TailStart(f.ctx, id, n)
		require.NoError(t, err)
		assert.Equal(t, want, start, "TailStart(%d)", n)
	}
	for _, tc := range []struct {
		read func(context.Context, string, int64, int) (EntryPage, error)
		seq  int64
		want []int64
		more bool
	}{
		{f.s.Entries, 0, []int64{3, 5}, true},
		{f.s.Entries, 4, []int64{5, 8}, false},
		{f.s.EntriesBefore, 9, []int64{5, 8}, true},
		{f.s.EntriesBefore, 7, []int64{3, 5}, false},
	} {
		page, err := tc.read(f.ctx, id, tc.seq, 2)
		require.NoError(t, err)
		require.Len(t, page.Entries, 2)
		assert.Equal(t, tc.want, []int64{page.Entries[0].Seq, page.Entries[1].Seq})
		assert.Equal(t, tc.more, page.HasMore, "seq=%d", tc.seq)
		assert.EqualValues(t, 10, page.LastSeq)
	}
}

// REST 分页（含消息快照）不应排在唯一的写连接后；WS 只补发快照上界以内的条目，含子 agent。
func TestEntryPagesDuringWrite(t *testing.T) {
	f := newFixture(t, Config{})
	const id = "T-window"
	f.seedEntries(id, 1)
	for _, file := range []string{"agent/sub.jsonl", "s.jsonl"} {
		_, err := f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: id, File: file, EntryID: file, Type: "message", Payload: []byte(`{}`)})
		require.NoError(t, err)
	}
	require.NoError(t, f.st.Q.SetThreadLeaf(f.ctx, db.SetThreadLeafParams{ID: id, LeafEntryID: new("s.jsonl")}))
	tx, err := f.st.DB.BeginTx(f.ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.ExecContext(f.ctx, `UPDATE threads SET leaf_entry_id = NULL WHERE id = ?`, id)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(f.ctx, time.Second)
	defer cancel()
	view, err := f.s.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, new("s.jsonl"), view.LeafEntryID)
	for _, tc := range []struct {
		read func(context.Context, string, int64, int) (EntryPage, error)
		want int64
	}{{f.s.Entries, 3}, {f.s.EntriesBefore, 1}} {
		page, err := tc.read(ctx, id, 2, 1)
		require.NoError(t, err)
		assert.EqualValues(t, 3, page.LastSeq)
		assert.Equal(t, new("s.jsonl"), page.LeafEntryID)
		require.Len(t, page.Entries, 1)
		assert.Equal(t, tc.want, page.Entries[0].Seq)
		assert.False(t, page.HasMore)
	}
	rows, err := f.s.EntriesRange(ctx, id, 1, 2, 100)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "agent/sub.jsonl", rows[0].File)
	rows, err = f.s.EntriesRange(ctx, id, 2, 2, 100)
	require.NoError(t, err)
	assert.Equal(t, []Entry{}, rows)
}

// 原位改写末条的父指针不改变叶子、序号或转录版本；重复打开必须沿新父链取来源。
func TestWindowTrailAfterSameSeqRewrite(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	const a = `{"type":"model_change","id":"a","modelId":"A"}`
	const b = `{"type":"model_change","id":"b","modelId":"B"}`
	_, end := f.appendLines(th, orb, "main.jsonl", 0, a, b, msgLine("u", "a", "user", 3))
	check := func(want string) {
		t.Helper()
		require.NoError(t, f.s.SubscribeWindow(f.ctx, th.id, 0, nil, 1, func(s Snapshot, after int64) {
			require.EqualValues(t, 2, after)
			require.Len(t, s.WindowTrail, 1)
			require.Equal(t, want, s.WindowTrail[0].EntryID)
		}))
	}
	check("a")
	check("a")
	f.appendLines(th, orb, "main.jsonl", end, msgLine("u", "b", "user", 3))
	check("b")
}
