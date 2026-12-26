package store

import (
	"context"
	"database/sql"
	"io/fs"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 升级只加空列并留下从头补的游标，不读条目：大库升级时不会卡住启动。退回旧版后能再升级。
func TestThreadModelRoleMigration(t *testing.T) {
	const version = 192
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	_, err = s.DB.ExecContext(ctx, `INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
		VALUES ('T-a', 'auto', 'idle', 0, 'd', 1, 1, 'work')`)
	require.NoError(t, err)
	for range 2 {
		_, err = p.DownTo(ctx, version-1)
		require.NoError(t, err)
		_, err = s.Q.GetStatsState(ctx, "model_role_cursor")
		require.ErrorIs(t, err, sql.ErrNoRows)
		_, err = p.UpTo(ctx, version)
		require.NoError(t, err)
		row, err := s.Q.GetThread(ctx, "T-a")
		require.NoError(t, err)
		assert.Nil(t, row.ModelRole)
		cur, err := s.Q.GetStatsState(ctx, "model_role_cursor")
		require.NoError(t, err)
		assert.Greater(t, cur, "T-ffffffff")
	}
}
