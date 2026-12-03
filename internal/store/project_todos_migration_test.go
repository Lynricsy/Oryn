package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// TestProjectTodosMigration 覆盖 0087：Down 删表、Up 重建；origin 的 CHECK；删项目级联删待办、删线程只把 thread_id 置空；
// ListProjectTodos 的顺序（未完成按 position 在前，已完成按 done_at 倒序在后）。
func TestProjectTodosMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	exec := func(q string, args ...any) error {
		_, err := s.DB.ExecContext(ctx, q, args...)
		return err
	}
	tableCount := `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'project_todos'`

	downTo(ctx, t, p, 86)
	assert.Zero(t, queryInt(ctx, t, s, tableCount), "Down 删掉表")
	_, err := p.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, queryInt(ctx, t, s, tableCount))

	for _, q := range []string{
		`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_a', 'a', 0, 1, 1)`,
		`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_b', 'b', 0, 1, 1)`,
		`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
			VALUES ('T-a', 'auto', 'idle', 0, 'd', 1, 1, 'work')`,
	} {
		require.NoError(t, exec(q))
	}
	ins := func(id, project string, pos int64, origin string) error {
		return s.Q.InsertProjectTodo(ctx, db.InsertProjectTodoParams{ID: id, ProjectID: project, Text: id, Position: pos,
			Origin: origin, CreatedAt: 1, UpdatedAt: 1})
	}
	require.Error(t, ins("ptd_bad", "prj_a", 1, "robot"), "origin 取非法值")
	require.NoError(t, ins("ptd_1", "prj_a", 2, "owner"))
	require.NoError(t, ins("ptd_2", "prj_a", 1, "assistant"))
	require.NoError(t, ins("ptd_3", "prj_a", 3, "agent"))
	require.NoError(t, ins("ptd_4", "prj_a", 4, "owner"))
	require.NoError(t, ins("ptd_b", "prj_b", 1, "owner"))
	require.NoError(t, exec(`UPDATE project_todos SET done_at = 10 WHERE id = 'ptd_3'`))
	require.NoError(t, exec(`UPDATE project_todos SET done_at = 20 WHERE id = 'ptd_4'`))

	rows, err := s.Q.ListProjectTodos(ctx, "prj_a")
	require.NoError(t, err)
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	assert.Equal(t, []string{"ptd_2", "ptd_1", "ptd_4", "ptd_3"}, ids, "未完成按 position，已完成按 done_at 倒序在后")

	require.NoError(t, exec(`UPDATE project_todos SET thread_id = 'T-a' WHERE id = 'ptd_1'`))
	require.NoError(t, exec(`DELETE FROM threads WHERE id = 'T-a'`))
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM project_todos WHERE id = 'ptd_1' AND thread_id IS NULL`), "删线程只解除关联")

	require.NoError(t, exec(`DELETE FROM projects WHERE id = 'prj_b'`))
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM project_todos WHERE project_id = 'prj_b'`), "删项目级联删待办")
}
