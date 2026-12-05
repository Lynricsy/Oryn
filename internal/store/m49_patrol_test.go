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

// TestM49PatrolMigration 覆盖 0112：建议表的同键 open 唯一、assistant_inbox 接受 kind = suggestion；Down 删掉 suggestion
// 收件、其余收件（含 restricted 与 bot_id）原样保留、kind 约束回到三种、建议表与 bots.patrol 删除；再 Up 可重放。
func TestM49PatrolMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	exec := func(q string, args ...any) error {
		_, err := s.DB.ExecContext(ctx, q, args...)
		return err
	}
	require.NoError(t, exec(`INSERT INTO bots (id, persona, is_primary, speech_since, created_at, updated_at, created_by, computer_binding, short_id)
		VALUES ('bot_b', '', 0, 1, 1, 1, 'owner', 'shared', 'bot_b')`))
	require.NoError(t, exec(`UPDATE bots SET patrol = 1 WHERE id = 'bot_b'`))
	require.Error(t, exec(`UPDATE bots SET patrol = 2 WHERE id = 'bot_b'`))
	require.NoError(t, exec(`INSERT INTO bot_patrol_state (bot_id, last_run_at) VALUES ('bot_b', 5)`))
	sug := `INSERT INTO bot_suggestions (id, bot_id, key, kind, title, why, ask, status, created_at) VALUES (?, 'bot_b', 'k', 'ci_failed', 't', 'w', 'a', ?, 1)`
	require.NoError(t, exec(sug, "bsg_1", "open"))
	require.Error(t, exec(sug, "bsg_2", "open"), "同键只能有一条 open")
	require.NoError(t, exec(sug, "bsg_3", "dismissed"))
	require.Error(t, exec(sug, "bsg_4", "started"))

	inbox := `INSERT INTO assistant_inbox (id, kind, source_id, source_name, thread_id, outcome, body, created_at, restricted, bot_id)
		VALUES (?, ?, 's', 'n', 'thr', 'o', 'b', 1, ?, ?)`
	require.NoError(t, exec(inbox, "inb_s", "suggestion", 0, "bot_b"))
	require.NoError(t, exec(inbox, "inb_r", "research", 1, nil))
	require.NoError(t, exec(inbox, "inb_t", "trigger", 0, "bot_b"))
	require.Error(t, exec(inbox, "inb_x", "nope", 0, nil))

	sub, err := fs.Sub(migrationsFS, "migrations")
	require.NoError(t, err)
	p, err := goose.NewProvider(database.DialectSQLite3, s.DB, sub)
	require.NoError(t, err)
	downTo(ctx, t, p, 111)

	type row struct {
		ID, Kind   string
		Restricted int64
		BotID      *string
	}
	var rows []row
	rs, err := s.DB.QueryContext(ctx, `SELECT id, kind, restricted, bot_id FROM assistant_inbox ORDER BY id`)
	require.NoError(t, err)
	for rs.Next() {
		var r row
		require.NoError(t, rs.Scan(&r.ID, &r.Kind, &r.Restricted, &r.BotID))
		rows = append(rows, r)
	}
	require.NoError(t, rs.Err())
	require.NoError(t, rs.Close())
	bot := "bot_b"
	assert.Equal(t, []row{{"inb_r", "research", 1, nil}, {"inb_t", "trigger", 0, &bot}}, rows)
	require.Error(t, exec(inbox, "inb_s2", "suggestion", 0, nil))
	for _, tbl := range []string{"bot_suggestions", "bot_patrol_state"} {
		var n int
		require.NoError(t, s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, tbl).Scan(&n))
		assert.Zero(t, n, tbl)
	}
	require.Error(t, exec(`UPDATE bots SET patrol = 1`))

	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.NoError(t, exec(inbox, "inb_s3", "suggestion", 0, nil))
	var n int
	require.NoError(t, s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM assistant_inbox WHERE delivered_at IS NULL`).Scan(&n))
	assert.Equal(t, 3, n)
}
