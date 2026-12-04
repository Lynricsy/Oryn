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

// TestM41MigrationMovesAssistantIdentity 覆盖 0094：全局助手的名字与头像迁成主 Bot；没有所有者行时也建一个空身份的主 Bot；
// Down 退掉全部新表，再 Up 可重放。
func TestM41MigrationMovesAssistantIdentity(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	exec := func(q string) {
		t.Helper()
		_, err := s.DB.ExecContext(ctx, q)
		require.NoError(t, err)
	}
	count := func(q string) int { return queryInt(ctx, t, s, q) }

	downTo(ctx, t, p, 93)
	_, err = p.UpTo(ctx, 94)
	require.NoError(t, err)
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM bots WHERE id = 'bot_primary' AND is_primary = 1 AND name IS NULL AND avatar_icon IS NULL`),
		"没有所有者行：主 Bot 身份为空")

	downTo(ctx, t, p, 93)
	exec(`INSERT INTO owner (id, display_name, user_handle, created_at, assistant_name, assistant_avatar_icon) VALUES (1, 'o', x'01', 1, '酒狐', '🦊')`)
	_, err = p.UpTo(ctx, 94)
	require.NoError(t, err)
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM bots WHERE is_primary = 1 AND name = '酒狐' AND avatar_icon = '🦊' AND avatar_image IS NULL AND persona = '' AND speech_since > 0`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM bots`), "恰有一个 Bot")

	downTo(ctx, t, p, 93)
	assert.Zero(t, count(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('bots', 'main_messages', 'bot_skills')`))
	_, err = p.UpTo(ctx, latestVersion(t, p))
	require.NoError(t, err)
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM bots WHERE name = '酒狐'`))
}
