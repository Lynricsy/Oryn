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

// TestM49MemoryHistoryMigration 覆盖 0113：改动清单与主题版本的约束、主题版本随主题删除、备忘旧版随 Bot 删除；
// Down 删掉三张表与 pinned_version_id，Up 再建回来。
func TestM49MemoryHistoryMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	exec := func(q string, args ...any) error {
		_, err := s.DB.ExecContext(ctx, q, args...)
		return err
	}
	count := func(q string) int {
		t.Helper()
		var n int
		require.NoError(t, s.DB.QueryRowContext(ctx, q).Scan(&n))
		return n
	}
	m44Bot(ctx, t, s.Q, "bot_b")
	require.NoError(t, exec(`INSERT INTO owner_memory_topics (model_id, name, scope, created_at, updated_at) VALUES ('owner-topic-a', 'A', 'a', 1, 1)`))
	require.NoError(t, exec(`INSERT INTO owner_memory_topic_versions (id, model_id, content, content_hash, captured_at, source)
		VALUES ('omv_1', 'owner-topic-a', 'x', 'h', 1, 'observed')`))
	require.NoError(t, exec(`UPDATE owner_memory_topics SET pinned_version_id = 'omv_1' WHERE model_id = 'owner-topic-a'`))
	require.Error(t, exec(`INSERT INTO owner_memory_topic_versions (id, model_id, content_hash, captured_at, source)
		VALUES ('omv_2', 'owner-topic-a', 'h', 1, 'history')`), "source 有 CHECK")
	require.NoError(t, exec(`INSERT INTO owner_memory_changes (id, at, kind, actor, undoable) VALUES ('omc_1', 1, 'topic_created', 'daily', 1)`))
	require.Error(t, exec(`INSERT INTO owner_memory_changes (id, at, kind, actor) VALUES ('omc_2', 1, 'topic_renamed', 'daily')`), "kind 有 CHECK")
	require.Error(t, exec(`INSERT INTO owner_memory_changes (id, at, kind, actor) VALUES ('omc_3', 1, 'topic_kept', 'tidy')`), "actor 有 CHECK")
	require.NoError(t, exec(`INSERT INTO bot_notes_versions (bot_id, text, saved_at, actor) VALUES ('bot_b', 'old', 1, 'owner')`))
	require.Error(t, exec(`INSERT INTO bot_notes_versions (bot_id, text, saved_at, actor) VALUES ('bot_b', 'old', 1, 'daily')`), "actor 有 CHECK")
	require.Error(t, exec(`INSERT INTO bot_notes_versions (bot_id, text, saved_at, actor) VALUES ('bot_none', 'old', 1, 'owner')`), "bot_id 有外键")

	require.NoError(t, exec(`DELETE FROM owner_memory_topics WHERE model_id = 'owner-topic-a'`))
	assert.Zero(t, count(`SELECT COUNT(*) FROM owner_memory_topic_versions`), "版本随主题删除")
	require.NoError(t, exec(`DELETE FROM bots WHERE id = 'bot_b'`))
	assert.Zero(t, count(`SELECT COUNT(*) FROM bot_notes_versions`), "备忘旧版随 Bot 删除")

	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	downTo(ctx, t, p, 112)
	for _, tbl := range []string{"owner_memory_changes", "owner_memory_topic_versions", "bot_notes_versions"} {
		assert.Zero(t, count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = '`+tbl+`'`), tbl)
	}
	assert.Zero(t, count(`SELECT COUNT(*) FROM pragma_table_info('owner_memory_topics') WHERE name = 'pinned_version_id'`))

	_, err = p.UpTo(ctx, 113)
	require.NoError(t, err)
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM pragma_table_info('owner_memory_topics') WHERE name = 'pinned_version_id'`))
	assert.Equal(t, 3, count(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table'
		AND name IN ('owner_memory_changes', 'owner_memory_topic_versions', 'bot_notes_versions')`))
}
