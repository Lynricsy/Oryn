package store

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// TestProjectTodoSpaceEditsUpgrade 覆盖 0155：从停在 0147（v0.3.3）、已有待办的库一路升到最新，旧待办的文字、来源与完成记录
// 不变，新列取缺省值；升级后协调者的改动能写入，删待办连记录一起删。
func TestProjectTodoSpaceEditsUpgrade(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	conn, err := sql.Open("sqlite", dsn(filepath.Join(dir, FileName)))
	require.NoError(t, err)
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, conn, sub)
	require.NoError(t, err)
	_, err = p.UpTo(ctx, 147)
	require.NoError(t, err)
	for _, q := range []string{
		`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_a', 'a', 0, 1, 1)`,
		`INSERT INTO project_todos (id, project_id, text, position, origin, created_at, updated_at) VALUES ('ptd_1', 'prj_a', 'open', 1, 'owner', 1, 1)`,
		`INSERT INTO project_todos (id, project_id, text, position, origin, source_thread_id, done_at, done_thread_id, done_commit, created_at, updated_at)
			VALUES ('ptd_2', 'prj_a', 'done', 2, 'agent', 'T-src', 5, 'T-done', 'abcdef1', 1, 5)`,
	} {
		_, err := conn.ExecContext(ctx, q)
		require.NoError(t, err)
	}
	require.NoError(t, conn.Close())

	s := openTemp(t, dir)
	rows, err := s.Q.ListProjectTodos(ctx, "prj_a")
	require.NoError(t, err)
	assert.Equal(t, []db.ProjectTodo{
		{ID: "ptd_1", ProjectID: "prj_a", Text: "open", Position: 1, Origin: "owner", CreatedAt: 1, UpdatedAt: 1},
		{ID: "ptd_2", ProjectID: "prj_a", Text: "done", Position: 2, Origin: "agent", SourceThreadID: new("T-src"), DoneAt: new(int64(5)),
			DoneThreadID: new("T-done"), DoneCommit: new("abcdef1"), CreatedAt: 1, UpdatedAt: 5},
	}, rows)

	require.NoError(t, s.Q.InsertProjectTodoSpaceEdit(ctx, db.InsertProjectTodoSpaceEditParams{TodoID: "ptd_1", ThreadID: "T-chat", At: 6, Action: "done"}))
	_, err = s.Q.DeleteProjectTodo(ctx, db.DeleteProjectTodoParams{ID: "ptd_1", ProjectID: "prj_a"})
	require.NoError(t, err)
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM project_todo_space_edits`))
}
