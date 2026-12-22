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

// 0149：定时表重建保留运行记录、Webhook 与 0106 之后加的列；归属按最后一次定义它的操作记录回填；Down 把 out_of_scope 记为
// user，之后能再 Up。
func TestSpaceScopeMigration(t *testing.T) {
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

	downTo(ctx, t, p, 148)
	exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind) VALUES
		('T-space', 'auto', 'idle', 0, 'd', 1, 1, 'space'), ('T-asst', 'auto', 'idle', 0, 'd', 1, 1, 'assistant'),
		('T-a', 'auto', 'idle', 0, 'd', 1, 1, 'work'), ('T-b', 'auto', 'idle', 0, 'd', 1, 1, 'work'),
		('T-c', 'auto', 'idle', 0, 'd', 1, 1, 'work'), ('T-d', 'auto', 'idle', 0, 'd', 1, 1, 'work')`)
	exec(`INSERT INTO spaces (id, name, thread_id, created_at, updated_at) VALUES ('spc_1', 's', 'T-space', 1, 1)`)
	exec(`INSERT INTO schedules (id, mode, thread_id, kind, timezone, prompt, created_by, created_at, updated_at, bot_id, self_initiated) VALUES
		('sch_a', 'thread', 'T-a', 'every', 'UTC', 'p', 'agent', 1, 1, 'bot_x', 1),
		('sch_b', 'thread', 'T-b', 'every', 'UTC', 'p', 'agent', 1, 1, NULL, 0),
		('sch_c', 'thread', 'T-c', 'every', 'UTC', 'p', 'user', 1, 1, NULL, 0),
		('sch_d', 'thread', 'T-d', 'every', 'UTC', 'p', 'agent', 1, 1, NULL, 0)`)
	exec(`INSERT INTO schedule_runs (id, schedule_id, trigger, scheduled_for, started_at, status) VALUES ('run_1', 'sch_a', 'schedule', 1, 1, 'completed')`)
	exec(`INSERT INTO schedule_webhooks (schedule_id, key_hash, created_at, rotated_at) VALUES ('sch_a', 'kh', 1, 1)`)
	exec(`INSERT INTO coord_actions (id, ts, actor_kind, actor_thread_id, origin, action, schedule_id, summary, ok) VALUES
		('c1', 1, 'space', 'T-space', 'owner', 'set_schedule', 'sch_a', 'n · every 1h · thread', 1),
		('c2', 2, 'assistant', 'T-asst', 'owner', 'set_schedule', 'sch_a', 'pause · n · every 1h · thread', 1),
		('c3', 1, 'space', 'T-space', 'owner', 'set_schedule', 'sch_b', 'n · every 1h · thread', 1),
		('c4', 2, 'assistant', 'T-asst', 'owner', 'set_schedule', 'sch_b', 'n · every 2h · thread', 1),
		('c5', 1, 'space', 'T-space', 'owner', 'set_schedule', 'sch_c', 'n · every 1h · thread', 1),
		('c6', 1, 'space', 'T-space', 'owner', 'set_schedule', 'sch_d', 'set', 0)`)

	_, err = p.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedules WHERE coordinator_space_id = 'spc_1'`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedules WHERE id = 'sch_a' AND coordinator_space_id = 'spc_1' AND bot_id = 'bot_x' AND self_initiated = 1`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedule_runs WHERE schedule_id = 'sch_a'`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedule_webhooks WHERE schedule_id = 'sch_a'`))

	// 线程不在 Space 里、Space 没有项目：只暂停协调者设的那条
	paused, err := s.Q.PauseSchedulesOutOfScope(ctx, 5)
	require.NoError(t, err)
	assert.Equal(t, []string{"sch_a"}, paused)

	downTo(ctx, t, p, 148)
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedules WHERE id = 'sch_a' AND enabled = 0 AND paused_reason = 'user' AND bot_id = 'bot_x' AND self_initiated = 1`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedule_runs`))
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM schedule_webhooks`))
	_, err = p.Up(ctx)
	require.NoError(t, err)

	// 删除 Space：定时保留，归属置空
	exec(`DELETE FROM threads WHERE id = 'T-space'`)
	assert.Equal(t, 4, count(`SELECT COUNT(*) FROM schedules WHERE coordinator_space_id IS NULL`))
}
