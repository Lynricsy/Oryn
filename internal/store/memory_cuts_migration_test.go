package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 0181：配置过记忆的安装给已有对话的工作线程一律设分界，升级前已受理、还没读到的消息记进 held；没配置过的不设。已有的记忆登记不动。
func TestMemoryCutsMigration(t *testing.T) {
	ctx := context.Background()
	for _, configured := range []bool{true, false} {
		conn, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "oryn.db")))
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		conn.SetMaxOpenConns(1)
		s := &Store{DB: conn}
		p := githubProvider(t, s)
		_, err = p.UpTo(ctx, 180)
		require.NoError(t, err)
		exec := func(q string) { t.Helper(); _, err := s.DB.ExecContext(ctx, q); require.NoError(t, err) }
		for _, id := range []string{"T-1", "T-empty", "T-space"} {
			exec(`INSERT INTO threads (id, title, state, session_dir, short_code, created_at, updated_at, state_changed_at) VALUES ('` + id + `', 't', 'idle', '` + id + `', '` + id + `', 1, 1, 1)`)
		}
		exec(`UPDATE threads SET kind = 'space' WHERE id = 'T-space'`)
		for _, id := range []string{"T-1", "T-space"} {
			exec(`INSERT INTO entries (thread_id, seq, file, entry_id, payload) VALUES ('` + id + `', 1, 's', 'e', '{}')`)
		}
		exec(`INSERT INTO thread_sends (thread_id, key, rev, state, created_at) VALUES ('T-1', 'open', 0, 'accepted', 1), ('T-1', 'gone', 0, 'done', 1)`)
		exec(`INSERT INTO memory_documents (document_id, project_id, thread_id, created_at, updated_at) VALUES ('d', 'p', 'T-1', 1, 1)`)
		if configured {
			exec(`INSERT INTO memory_settings (id, enabled, hindsight_url, updated_at) VALUES (1, 0, 'http://127.0.0.1:1', 1) ON CONFLICT (id) DO UPDATE SET hindsight_url = excluded.hindsight_url`)
		}
		_, err = p.UpTo(ctx, 181)
		require.NoError(t, err)
		want := 0
		if configured {
			want = 1
		}
		assert.Equal(t, want, queryInt(ctx, t, s, `SELECT COUNT(*) FROM memory_cuts`))
		assert.Equal(t, want, queryInt(ctx, t, s, `SELECT COUNT(*) FROM memory_cuts WHERE thread_id = 'T-1' AND scope = 'agent' AND held = '["open"]' AND by = 'upgrade'`))
		assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM memory_documents`))
		downTo(ctx, t, p, 180)
		_, err = p.UpTo(ctx, 181)
		require.NoError(t, err)
	}
}
