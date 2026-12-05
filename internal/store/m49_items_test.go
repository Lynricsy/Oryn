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

// TestM49WorkItemsMigration 覆盖 0111：计数表只有一行、自增发号；状态、链接种类、写入方、邮件状态都有 CHECK；删事项连带
// 删链接与事件；Down 按反序删掉四张表，再 Up 可重放（计数器从 0 重新开始）。
func TestM49WorkItemsMigration(t *testing.T) {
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
	tables := func() int {
		return queryInt(ctx, t, s, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN
			('work_items', 'work_item_links', 'work_item_events', 'work_item_counter')`)
	}

	assert.Equal(t, 4, tables())
	n1, err := s.Q.NextWorkItemNumber(ctx)
	require.NoError(t, err)
	n2, err := s.Q.NextWorkItemNumber(ctx)
	require.NoError(t, err)
	assert.Equal(t, []int64{1, 2}, []int64{n1, n2})
	assert.Error(t, exec(`INSERT INTO work_item_counter (id, last) VALUES (2, 0)`), "计数表只有一行")

	require.NoError(t, exec(`INSERT INTO work_items (id, number, bot_id, title, status, created_by, created_at, updated_at, last_activity_at)
		VALUES ('wit_a', 1, 'bot_primary', 't', 'working', 'bot', 1, 1, 1)`))
	assert.Error(t, exec(`INSERT INTO work_items (id, number, bot_id, title, status, created_by, created_at, updated_at, last_activity_at)
		VALUES ('wit_b', 2, 'bot_primary', 't', 'needs_you', 'bot', 1, 1, 1)`), "needs_you 不存储")
	assert.Error(t, exec(`INSERT INTO work_items (id, number, bot_id, title, status, created_by, created_at, updated_at, last_activity_at)
		VALUES ('wit_c', 1, 'bot_primary', 't', 'planned', 'bot', 1, 1, 1)`), "编号唯一")
	assert.Error(t, exec(`INSERT INTO work_items (id, number, bot_id, title, status, created_by, created_at, updated_at, last_activity_at)
		VALUES ('wit_d', 3, 'bot_none', 't', 'planned', 'bot', 1, 1, 1)`), "Bot 外键")
	require.NoError(t, exec(`INSERT INTO work_item_links (item_id, kind, ref, added_event) VALUES ('wit_a', 'pr', 'a/b#1', 1)`))
	assert.Error(t, exec(`INSERT INTO work_item_links (item_id, kind, ref, added_event) VALUES ('wit_a', 'issue', 'x', 1)`))
	require.NoError(t, exec(`INSERT INTO work_item_events (item_id, kind, actor_kind, mail, created_at) VALUES ('wit_a', 'commented', 'owner', 'owed', 1)`))
	assert.Error(t, exec(`INSERT INTO work_item_events (item_id, kind, actor_kind, created_at) VALUES ('wit_a', 'commented', 'agent', 1)`))
	assert.Error(t, exec(`INSERT INTO work_item_events (item_id, kind, actor_kind, mail, created_at) VALUES ('wit_a', 'commented', 'bot', 'maybe', 1)`))
	require.NoError(t, exec(`DELETE FROM work_items WHERE id = 'wit_a'`))
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM work_item_links`), "连带删链接")
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM work_item_events`), "连带删事件")

	downTo(ctx, t, p, 110)
	assert.Zero(t, tables(), "Down 删表")
	_, err = p.UpTo(ctx, latestVersion(t, p))
	require.NoError(t, err)
	assert.Equal(t, 4, tables(), "再 Up 可重放")
	n1, err = s.Q.NextWorkItemNumber(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n1)
}
