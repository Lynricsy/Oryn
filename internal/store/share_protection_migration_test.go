package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 0178：已有的分享从升级时刻起受保护，确认过命中的要重算放行的值；换值、删除、项目级联删除都把旧密文留给控制面换成指纹，
// 不保密的条目不留。
func TestShareProtectionMigration(t *testing.T) {
	ctx := context.Background()
	s, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), "oryn.db")))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	s.SetMaxOpenConns(1)
	p := githubProvider(t, &Store{DB: s})
	_, err = p.UpTo(ctx, 177)
	require.NoError(t, err)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := s.ExecContext(ctx, q, args...)
		require.NoError(t, err, q)
	}
	count := func(q string) (n int) {
		t.Helper()
		require.NoError(t, s.QueryRowContext(ctx, q).Scan(&n), q)
		return n
	}
	exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind) VALUES ('T-1', 'auto', 'idle', 0, 'd', 1, 1, 'work')`)
	exec(`INSERT INTO projects (id, name, created_at, updated_at) VALUES ('prj_1', 'p', 1, 1)`)
	for id, findings := range map[string]int{"shr_a": 0, "shr_b": 2} {
		exec(`INSERT INTO thread_shares (id, thread_id, slug, mode, findings, created_at) VALUES (?, 'T-1', ?, 'live', ?, 5)`, id, id, findings)
	}
	exec(`INSERT INTO secrets (id, name, mode, value_enc, created_at, updated_at) VALUES ('sec_1', 'A', 'env', x'01', 1, 3)`)
	exec(`INSERT INTO secrets (id, project_id, name, mode, secret, value_enc, created_at, updated_at) VALUES ('sec_2', 'prj_1', 'B', 'env', 1, x'02', 1, 4), ('sec_3', 'prj_1', 'C', 'env', 0, x'03', 1, 4)`)

	_, err = p.UpTo(ctx, 178)
	require.NoError(t, err)
	assert.Equal(t, 2, count(`SELECT COUNT(*) FROM thread_shares WHERE protected_from = (SELECT since FROM share_protection) AND protected_from > 5`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM thread_shares WHERE allow_pending = 1 AND id = 'shr_b'`))

	exec(`UPDATE secrets SET value_enc = x'11', updated_at = 9 WHERE id = 'sec_1'`)
	exec(`DELETE FROM projects WHERE id = 'prj_1'`)
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM retired_secret_values WHERE aad = 'A' AND value_enc = x'01' AND known_from = 3`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM retired_secret_values WHERE aad = 'project:prj_1:B' AND value_enc = x'02'`))
	assert.Equal(t, 2, count(`SELECT COUNT(*) FROM retired_secret_values`))

	_, err = p.DownTo(ctx, 177)
	require.NoError(t, err)
	assert.Equal(t, 2, count(`SELECT COUNT(*) FROM thread_shares`))
	exec(`DELETE FROM secrets`)
}
