package threads

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 协调宿主的主目录不见时，对话按库里的记录逐行写回，游标落在写回内容的末尾并先核对一遍；没有记录的新宿主什么也不写。
func TestRebuildCoordinatorHome(t *testing.T) {
	f := newFixture(t, Config{})
	orbID := f.orb("ready")
	empty := t.TempDir()
	require.NoError(t, f.s.RebuildCoordinatorHome(f.ctx, orbID, empty))
	left, err := os.ReadDir(empty)
	require.NoError(t, err)
	assert.Empty(t, left)

	th := f.coordThread(orbID, KindSpace, StateIdle)
	lines := []string{`{"type":"session","id":"s1"}`, `{"type":"message","id":"m1","message":{"role":"user","content":"记住 7788"}}`}
	for i, l := range lines {
		_, err := f.s.st.DB.ExecContext(f.ctx, `INSERT INTO entries (thread_id, seq, file, entry_id, type, payload) VALUES (?, ?, 'a.jsonl', ?, 'message', ?)`, th.id, i+1, l[:3]+string(rune('0'+i)), l)
		require.NoError(t, err)
	}
	home := t.TempDir()
	require.NoError(t, f.s.RebuildCoordinatorHome(f.ctx, orbID, home))
	b, err := os.ReadFile(filepath.Join(home, ".oryn", "threads", th.id, "a.jsonl"))
	require.NoError(t, err)
	assert.Equal(t, lines[0]+"\n"+lines[1]+"\n", string(b))
	c, err := f.s.st.Q.GetEntryCursor(f.ctx, db.GetEntryCursorParams{ThreadID: th.id, File: "a.jsonl"})
	require.NoError(t, err)
	assert.Equal(t, int64(len(b)), c.ByteOffset)
	assert.EqualValues(t, cursorVerify, c.State)
}
