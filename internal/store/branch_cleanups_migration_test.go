package store

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 0206 从上一版（0205）的库升上来：旧的采样原样保留、分支名是空的，清理记录随项目删除；退回去再升一次也不丢采样。
func TestBranchCleanupsUpgrade(t *testing.T) {
	ctx := t.Context()
	conn, err := sql.Open("sqlite", dsn(filepath.Join(t.TempDir(), FileName)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	p := githubProvider(t, &Store{DB: conn})
	exec := func(q string) {
		t.Helper()
		_, err := conn.ExecContext(ctx, q)
		require.NoError(t, err)
	}
	_, err = p.UpTo(ctx, 205)
	require.NoError(t, err)
	exec(`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_1', 'a', 0, 1, 1)`)
	exec(`INSERT INTO threads (id, title, project_id, session_dir, state_changed_at, created_at, updated_at) VALUES ('T-1', '旧线程', 'prj_1', '', 1, 1, 1)`)
	exec(`INSERT INTO thread_work_states (thread_id, project_id, head, uncommitted, commits, sampled_at, state, unpushed, checked_at)
		VALUES ('T-1', 'prj_1', 'abc', 2, '["abc"]', 10, 'unpushed', 1, 20)`)
	const old = `SELECT thread_id, project_id, head, uncommitted, commits, sampled_at, state, unpushed, checked_at FROM thread_work_states`
	want := dumpRows(t, conn, old)
	require.Len(t, want, 1)

	const add = `INSERT INTO branch_cleanups (project_id, repo_id, run, name, sha, branch, created_at) VALUES ('prj_1', 'R_1', 'r', 'feat/a', 'abc', '{}', 30)`
	for range 2 {
		_, err = p.UpTo(ctx, 206)
		require.NoError(t, err)
		assert.Equal(t, want, dumpRows(t, conn, old))
		assert.Equal(t, "1", scalarString(t, conn, `SELECT count(*) FROM thread_work_states WHERE branch IS NULL`))
		assert.Equal(t, "0", scalarString(t, conn, `SELECT count(*) FROM branch_cleanups`))
		exec(add)
		downTo(ctx, t, p, 205)
		assert.Equal(t, want, dumpRows(t, conn, old))
	}
	_, err = p.UpTo(ctx, 206)
	require.NoError(t, err)
	exec(add)
	assert.Empty(t, dumpRows(t, conn, `PRAGMA foreign_key_check`))
	assert.Equal(t, "ok", scalarString(t, conn, `PRAGMA integrity_check`))
	exec(`DELETE FROM threads WHERE id = 'T-1'`)
	exec(`DELETE FROM projects WHERE id = 'prj_1'`)
	assert.Equal(t, "0", scalarString(t, conn, `SELECT count(*) FROM branch_cleanups`))
}
