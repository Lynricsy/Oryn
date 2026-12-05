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

// m48Provider 打开一个新库并退回 0109（还没有 origin_bot_id）。
func m48Provider(ctx context.Context, t *testing.T) (*Store, *goose.Provider) {
	t.Helper()
	s := openTemp(t, t.TempDir())
	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	downTo(ctx, t, p, 109)
	return s, p
}

// m48BotSQL 建专职 Bot bot_b：库退回到 0109，只写那时就有的列（sqlc 的 InsertBot 带着后来加的列）。
const m48BotSQL = `INSERT INTO bots (id, persona, is_primary, speech_since, created_at, updated_at, created_by, computer_binding,
	short_id) VALUES ('bot_b', '', 0, 1, 10, 10, 'owner', 'shared', 'bot_b')`

// m48Origin 读一条线程的 origin_bot_id（NULL 为 ""）。
func m48Origin(ctx context.Context, t *testing.T, s *Store, id string) string {
	t.Helper()
	var v sql.NullString
	require.NoError(t, s.DB.QueryRowContext(ctx, `SELECT origin_bot_id FROM threads WHERE id = ?`, id).Scan(&v))
	return v.String
}

// TestM48MigrationBackfill 覆盖 0110 的回填（表驱动）：助手对话直接派出的工作线程取父对话的 Bot（bot_id NULL = 主 Bot），
// 往下两层（thread.create 的孙线程与 fork）继承、第 4 层不回填；助手对话直接 fork 出的、Space 协调者派出的、手动建的
// 不回填；定时按 hand_to_assistant = 1 OR (created_by = 'agent' AND space_id IS NULL)；GitHub 触发按交给助手的规则
// （rule_id，旧行回落 trigger_id）。
func TestM48MigrationBackfill(t *testing.T) {
	ctx := context.Background()
	s, p := m48Provider(ctx, t)
	exec := func(q string) {
		t.Helper()
		_, err := s.DB.ExecContext(ctx, q)
		require.NoError(t, err)
	}
	exec(m48BotSQL)
	exec(`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_1', 'p1', 1, 1, 1)`)
	exec(`INSERT INTO schedules (id, mode, name, kind, timezone, prompt, created_by, created_at, updated_at, hand_to_assistant, bot_id,
			space_id)
		VALUES ('sch_h', 'new_thread', 'h', 'manual', 'UTC', 'p', 'user', 1, 1, 1, NULL, NULL),
		       ('sch_a', 'new_thread', 'a', 'manual', 'UTC', 'p', 'agent', 1, 1, 0, 'bot_b', NULL),
		       ('sch_ap', 'new_thread', 'ap', 'manual', 'UTC', 'p', 'agent', 1, 1, 0, NULL, NULL),
		       ('sch_as', 'new_thread', 'as', 'manual', 'UTC', 'p', 'agent', 1, 1, 0, NULL, 'spc_1'),
		       ('sch_u', 'new_thread', 'u', 'manual', 'UTC', 'p', 'user', 1, 1, 0, 'bot_b', NULL),
		       ('sch_up', 'new_thread', 'up', 'manual', 'UTC', 'p', 'user', 1, 1, 0, NULL, NULL)`)
	exec(`INSERT INTO github_triggers (id, project_id, name, event, prompt, created_at, updated_at, hand_to_assistant, bot_id)
		VALUES ('ght_b', 'prj_1', 'b', 'issue_opened', 'x', 1, 1, 1, 'bot_b'),
		       ('ght_p', 'prj_1', 'p', 'issue_opened', 'x', 1, 1, 1, NULL),
		       ('ght_n', 'prj_1', 'n', 'issue_opened', 'x', 1, 1, 0, 'bot_b')`)
	// 列：id, kind, bot_id, parent_thread_id, forked_from_entry_id, schedule_id
	exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind, bot_id,
			parent_thread_id, forked_from_entry_id, schedule_id)
		SELECT column1, 'auto', 'idle', 0, 'd', 1, 1, column2, column3, column4, column5, column6 FROM (VALUES
			('A-p', 'assistant', NULL, NULL, NULL, NULL),
			('A-b', 'assistant', 'bot_b', NULL, NULL, NULL),
			('S-1', 'space', NULL, NULL, NULL, NULL),
			('W-p', 'work', NULL, 'A-p', NULL, NULL),
			('W-b', 'work', NULL, 'A-b', NULL, NULL),
			('W-b2', 'work', NULL, 'W-b', NULL, NULL),
			('W-b3', 'work', NULL, 'W-b2', NULL, NULL),
			('W-b4', 'work', NULL, 'W-b3', NULL, NULL),
			('W-bf', 'work', NULL, 'W-b', 'e1', NULL),
			('W-af', 'work', NULL, 'A-b', 'e1', NULL),
			('W-s', 'work', NULL, 'S-1', NULL, NULL),
			('W-s2', 'work', NULL, 'W-s', NULL, NULL),
			('W-own', 'work', NULL, NULL, NULL, NULL),
			('W-sh', 'work', NULL, NULL, NULL, 'sch_h'),
			('W-sa', 'work', NULL, NULL, NULL, 'sch_a'),
			('W-su', 'work', NULL, NULL, NULL, 'sch_u'),
			('W-sap', 'work', NULL, NULL, NULL, 'sch_ap'),
			('W-sas', 'work', NULL, NULL, NULL, 'sch_as'),
			('W-sup', 'work', NULL, NULL, NULL, 'sch_up'),
			('W-sh2', 'work', NULL, 'W-sh', NULL, NULL),
			('W-gb', 'work', NULL, NULL, NULL, NULL),
			('W-gp', 'work', NULL, NULL, NULL, NULL),
			('W-gn', 'work', NULL, NULL, NULL, NULL))`)
	exec(`INSERT INTO thread_issues (repo_id, number, thread_id, trigger_id, rule_id, created_at)
		VALUES (1, 1, 'W-gb', 'ght_b', 'ght_b', 1), (1, 2, 'W-gp', 'ght_p', NULL, 1), (1, 3, 'W-gn', 'ght_n', 'ght_n', 1)`)

	_, err := p.UpTo(ctx, 110)
	require.NoError(t, err)
	for _, tc := range []struct {
		id, want, why string
	}{
		{"A-p", "", "助手对话本身不是派出的"},
		{"A-b", "", "助手对话本身不是派出的"},
		{"W-p", "bot_primary", "父对话 bot_id NULL = 主 Bot"},
		{"W-b", "bot_b", "专职 Bot 的对话派出"},
		{"W-b2", "bot_b", "thread.create 的孙线程（第 2 层）"},
		{"W-b3", "bot_b", "第 3 层"},
		{"W-b4", "", "超过 3 层不回填"},
		{"W-bf", "bot_b", "工作线程的 fork 继承"},
		{"W-af", "", "直接挂在助手对话下的 fork 不算派出"},
		{"W-s", "", "Space 协调者不是 Bot"},
		{"W-s2", "", "Space 派出的线程的子线程同样没有"},
		{"W-own", "", "主人手动建的"},
		{"W-sh", "bot_primary", "交给助手的定时，bot_id NULL = 主 Bot"},
		{"W-sa", "bot_b", "专职 Bot 用 set_schedule 建的定时"},
		{"W-sap", "bot_primary", "主 Bot 自建、未交给助手的定时（bot_id NULL）"},
		{"W-sas", "", "Space 协调者建的定时（带 space_id）"},
		{"W-su", "", "主人建的普通定时"},
		{"W-sup", "", "主人建的普通定时，bot_id NULL"},
		{"W-sh2", "bot_primary", "定时线程派出的子线程继承"},
		{"W-gb", "bot_b", "交给专职 Bot 的触发规则"},
		{"W-gp", "bot_primary", "旧行只有 trigger_id；bot_id NULL = 主 Bot"},
		{"W-gn", "", "不交给助手的触发规则"},
	} {
		assert.Equal(t, tc.want, m48Origin(ctx, t, s, tc.id), "%s：%s", tc.id, tc.why)
	}
}

// TestM48MigrationNoPrimaryBot 覆盖回填的外键保护：主 Bot 行缺失时指向主 Bot 的来源不回填、迁移不失败；专职 Bot 照常。
func TestM48MigrationNoPrimaryBot(t *testing.T) {
	ctx := context.Background()
	s, p := m48Provider(ctx, t)
	exec := func(q string) {
		t.Helper()
		_, err := s.DB.ExecContext(ctx, q)
		require.NoError(t, err)
	}
	exec(`DELETE FROM bots WHERE id = 'bot_primary'`)
	exec(m48BotSQL)
	exec(`INSERT INTO schedules (id, mode, name, kind, timezone, prompt, created_by, created_at, updated_at, hand_to_assistant)
		VALUES ('sch_h', 'new_thread', 'h', 'manual', 'UTC', 'p', 'user', 1, 1, 1)`)
	exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind, bot_id,
			parent_thread_id, schedule_id)
		SELECT column1, 'auto', 'idle', 0, 'd', 1, 1, column2, column3, column4, column5 FROM (VALUES
			('A-p', 'assistant', NULL, NULL, NULL),
			('A-b', 'assistant', 'bot_b', NULL, NULL),
			('W-p', 'work', NULL, 'A-p', NULL),
			('W-b', 'work', NULL, 'A-b', NULL),
			('W-sh', 'work', NULL, NULL, 'sch_h'))`)
	_, err := p.UpTo(ctx, 110)
	require.NoError(t, err)
	assert.Empty(t, m48Origin(ctx, t, s, "W-p"))
	assert.Empty(t, m48Origin(ctx, t, s, "W-sh"))
	assert.Equal(t, "bot_b", m48Origin(ctx, t, s, "W-b"))
}

// TestM48MigrationReplay 覆盖 0110 的 Down / 再 Up：Down 删掉索引与列（线程行保留），再 Up 可重放并重新回填；
// 列引用 bots（外键）。
func TestM48MigrationReplay(t *testing.T) {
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
	objects := func() int {
		return queryInt(ctx, t, s, `SELECT (SELECT COUNT(*) FROM pragma_table_info('threads') WHERE name = 'origin_bot_id')
			+ (SELECT COUNT(*) FROM sqlite_master WHERE name = 'threads_origin_bot')`)
	}
	assert.Equal(t, 2, objects())
	require.NoError(t, exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
		VALUES ('A-p', 'auto', 'idle', 0, 'd', 1, 1, 'assistant')`))
	require.NoError(t, exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind,
		parent_thread_id, origin_bot_id) VALUES ('W-p', 'auto', 'idle', 0, 'd', 1, 1, 'work', 'A-p', 'bot_primary')`))
	assert.Error(t, exec(`UPDATE threads SET origin_bot_id = 'bot_none' WHERE id = 'W-p'`), "origin_bot_id 引用 bots")

	downTo(ctx, t, p, 109)
	assert.Zero(t, objects(), "Down 删掉索引与列")
	assert.Equal(t, 2, queryInt(ctx, t, s, `SELECT COUNT(*) FROM threads`), "线程行保留")

	_, err = p.UpTo(ctx, latestVersion(t, p))
	require.NoError(t, err)
	assert.Equal(t, 2, objects(), "再 Up 可重放")
	assert.Equal(t, "bot_primary", m48Origin(ctx, t, s, "W-p"), "再 Up 重新回填")
}
