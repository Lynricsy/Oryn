package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestProjectLinksMigration 覆盖 0122：Up 建出 project_links / orb_repos 并按 (thread_id, project_id) 重建 thread_work_states，
// 现有行回填线程的项目、没有项目的线程的行丢弃；约束（自关联、同项目挂载名唯一、state 取值）；Down 恢复原主键并删表。
func TestProjectLinksMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	exec := func(q string, args ...any) error {
		_, err := s.DB.ExecContext(ctx, q, args...)
		return err
	}
	tables := `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('project_links', 'orb_repos')`
	pk := `SELECT COUNT(*) FROM pragma_table_info('thread_work_states') WHERE pk > 0`

	downTo(ctx, t, p, 121)
	assert.Zero(t, queryInt(ctx, t, s, tables))
	for _, q := range []string{
		`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_a', 'a', 0, 1, 1)`,
		`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_b', 'b', 0, 1, 1)`,
		`INSERT INTO threads (id, project_id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
			VALUES ('T-a', 'prj_a', 'auto', 'idle', 0, 'd', 1, 1, 'work')`,
		`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
			VALUES ('T-n', 'auto', 'idle', 0, 'd', 1, 1, 'work')`,
		`INSERT INTO thread_work_states (thread_id, head, uncommitted, sampled_at, state) VALUES ('T-a', 'h1', 2, 5, 'unpushed')`,
		`INSERT INTO thread_work_states (thread_id, head, uncommitted, sampled_at) VALUES ('T-n', 'h2', 0, 5)`,
	} {
		require.NoError(t, exec(q))
	}
	assert.Equal(t, 1, queryInt(ctx, t, s, pk))

	_, err := p.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, queryInt(ctx, t, s, tables))
	assert.Equal(t, 2, queryInt(ctx, t, s, pk), "主键 (thread_id, project_id)")
	assert.Equal(t, 1, queryInt(ctx, t, s,
		`SELECT COUNT(*) FROM thread_work_states WHERE thread_id = 'T-a' AND project_id = 'prj_a' AND head = 'h1' AND state = 'unpushed'`),
		"现有行回填线程的项目，其余列保留")
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM thread_work_states WHERE thread_id = 'T-n'`), "没有项目的线程的行丢弃")
	require.NoError(t, exec(`INSERT INTO thread_work_states (thread_id, project_id, uncommitted, sampled_at) VALUES ('T-a', 'prj_b', 0, 6)`),
		"同一线程的另一个项目单独一行")

	require.Error(t, exec(`INSERT INTO project_links (project_id, linked_project_id, mount_name, created_at, updated_at) VALUES ('prj_a', 'prj_a', 'a', 1, 1)`), "不能关联自己")
	require.NoError(t, exec(`INSERT INTO project_links (project_id, linked_project_id, mount_name, created_at, updated_at) VALUES ('prj_a', 'prj_b', 'b', 1, 1)`))
	require.NoError(t, exec(`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_c', 'c', 0, 1, 1)`))
	require.Error(t, exec(`INSERT INTO project_links (project_id, linked_project_id, mount_name, created_at, updated_at) VALUES ('prj_a', 'prj_c', 'b', 1, 1)`), "同项目挂载名唯一")

	require.NoError(t, exec(`INSERT INTO providers (id, name, token_hash, created_at) VALUES ('prv_x', 'x', 'h', 1)`))
	require.NoError(t, exec(`INSERT INTO orbs (id, provider_id, type, cpus, memory_mb, image, state, state_changed_at, token_hash, created_at)
		VALUES ('orb_x', 'prv_x', 't', 1, 1, '', 'ready', 1, 't', 1)`))
	require.Error(t, exec(`INSERT INTO orb_repos (orb_id, project_id, mount_name, state, created_at) VALUES ('orb_x', 'prj_b', 'b', 'bogus', 1)`), "state 取值")
	require.NoError(t, exec(`INSERT INTO orb_repos (orb_id, project_id, mount_name, created_at) VALUES ('orb_x', 'prj_b', 'b', 1)`))
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM orb_repos WHERE state = 'pending'`), "缺省 pending")
	require.NoError(t, exec(`DELETE FROM projects WHERE id = 'prj_b'`))
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM orb_repos`), "删项目级联删挂载")
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM project_links`), "删项目级联删关联")

	downTo(ctx, t, p, 121)
	assert.Zero(t, queryInt(ctx, t, s, tables))
	assert.Equal(t, 1, queryInt(ctx, t, s, pk), "Down 恢复原主键")
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM thread_work_states WHERE thread_id = 'T-a' AND head = 'h1'`),
		"只保留线程自己项目的行")
}
