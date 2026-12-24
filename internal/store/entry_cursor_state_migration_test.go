package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 0170：发生过重写的线程（transcript_rev > 0）里有条目的文件标为待核对，仍有 stale 条目的标为重发未完成；
// 没重写过的线程、只推进了游标而没有条目的文件（fork 产物）照常续传。游标本身不变。
func TestEntryCursorStateMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	downTo(ctx, t, p, 167)
	exec := func(q string, args ...any) {
		_, err := s.DB.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	for id, rev := range map[string]int{"T-plain": 0, "T-rewritten": 2} {
		exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind, transcript_rev)
			VALUES (?, 'auto', 'idle', 0, 'd', 1, 1, 'work', ?)`, id, rev)
	}
	seq := 0
	file := func(thread, name string, stale ...int) {
		exec(`INSERT INTO entry_cursors (thread_id, file, byte_offset) VALUES (?, ?, 100)`, thread, name)
		for _, st := range stale {
			seq++
			exec(`INSERT INTO entries (thread_id, seq, file, entry_id, type, payload, stale) VALUES (?, ?, ?, ?, 'message', '{}', ?)`, thread, seq, name, seq, st)
		}
	}
	file("T-plain", "a.jsonl", 0, 0)
	file("T-plain", "half.jsonl", 1, 0)
	file("T-rewritten", "a.jsonl", 0, 0)
	file("T-rewritten", "a/task.jsonl", 0)
	file("T-rewritten", "half.jsonl", 0, 1)
	file("T-rewritten", "fork-product.jsonl")

	_, err := p.UpTo(ctx, 170)
	require.NoError(t, err)
	states := func() map[string]int {
		rows, err := s.DB.QueryContext(ctx, `SELECT thread_id || '/' || file, state, byte_offset FROM entry_cursors`)
		require.NoError(t, err)
		defer rows.Close()
		got := map[string]int{}
		for rows.Next() {
			var k string
			var state, off int
			require.NoError(t, rows.Scan(&k, &state, &off))
			assert.Equal(t, 100, off)
			got[k] = state
		}
		return got
	}
	assert.Equal(t, map[string]int{
		"T-plain/a.jsonl": 0, "T-plain/half.jsonl": 2,
		"T-rewritten/a.jsonl": 1, "T-rewritten/a/task.jsonl": 1, "T-rewritten/half.jsonl": 2, "T-rewritten/fork-product.jsonl": 0,
	}, states())

	// 0171：其余有条目的文件也核对一次——重写没留下记录的旧线程只能靠比内容找出来
	_, err = p.UpTo(ctx, 171)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{
		"T-plain/a.jsonl": 1, "T-plain/half.jsonl": 2,
		"T-rewritten/a.jsonl": 1, "T-rewritten/a/task.jsonl": 1, "T-rewritten/half.jsonl": 2, "T-rewritten/fork-product.jsonl": 0,
	}, states())
	downTo(ctx, t, p, 167)
}
