package store

import (
	"context"
	"io/fs"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestM49FirstRunMigration 覆盖 0114：bots.first_run 缺省 0（不回填，旧行视为已上手）、只能是 0 / 1；Down 删掉列（行保留），
// 再 Up 可重放。
func TestM49FirstRunMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	exec := func(q string) error {
		_, err := s.DB.ExecContext(ctx, q)
		return err
	}
	hasColumn := func() int {
		return queryInt(ctx, t, s, `SELECT COUNT(*) FROM pragma_table_info('bots') WHERE name = 'first_run'`)
	}

	downTo(ctx, t, p, 113)
	assert.Zero(t, hasColumn())
	require.NoError(t, exec(`INSERT INTO bots (id, persona, is_primary, speech_since, created_at, updated_at, created_by, computer_binding, short_id)
		VALUES ('bot_old', 'p', 0, 0, 1, 1, 'owner', 'shared', 'oldoldol')`))

	_, err = p.UpTo(ctx, latestVersion(t, p))
	require.NoError(t, err)
	assert.Equal(t, 1, hasColumn())
	assert.Zero(t, queryInt(ctx, t, s, `SELECT first_run FROM bots WHERE id = 'bot_old'`), "旧行不回填")
	require.NoError(t, exec(`UPDATE bots SET first_run = 1 WHERE id = 'bot_old'`))
	assert.Error(t, exec(`UPDATE bots SET first_run = 2 WHERE id = 'bot_old'`), "只能是 0 / 1")

	downTo(ctx, t, p, 113)
	assert.Zero(t, hasColumn(), "Down 删掉列")
	assert.Equal(t, 1, queryInt(ctx, t, s, `SELECT COUNT(*) FROM bots WHERE id = 'bot_old'`), "行保留")
	_, err = p.UpTo(ctx, latestVersion(t, p))
	require.NoError(t, err)
	assert.Equal(t, 1, hasColumn(), "再 Up 可重放")
}
