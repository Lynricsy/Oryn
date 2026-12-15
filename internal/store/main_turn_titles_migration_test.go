package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// TestMainTurnTitlesMigration 覆盖 0132：Down 删表与开关列、Up 重建；开关缺省开；认领只在没有行时成功，失败的行到了
// retry_before 才能再认领，成功的行不再认领；删线程级联删标题；列表按回合时间从新到旧、只列成功的。
func TestMainTurnTitlesMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	tableCount := `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'main_turn_titles'`

	downTo(ctx, t, p, 131)
	assert.Zero(t, queryInt(ctx, t, s, tableCount), "Down 删掉表")
	_, err := p.Up(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, queryInt(ctx, t, s, tableCount))

	_, err = s.DB.ExecContext(ctx, `INSERT INTO assistant_settings (id, updated_at) VALUES (1, 1)`)
	require.NoError(t, err)
	set, err := s.Q.GetAssistantSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), set.TurnTitles, "缺省开")

	_, err = s.DB.ExecContext(ctx, `INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
		VALUES ('T-a', 'auto', 'idle', 0, 'd', 1, 1, 'work')`)
	require.NoError(t, err)
	claim := func(entry string, turnAt, at int64) int64 {
		n, err := s.Q.ClaimMainTurnTitle(ctx, db.ClaimMainTurnTitleParams{
			ThreadID: "T-a", TurnEntryID: entry, BotID: "bot_primary", TurnAt: turnAt, AttemptedAt: at,
		})
		require.NoError(t, err)
		return n
	}
	reclaim := func(entry string, at, before int64) int64 {
		n, err := s.Q.ReclaimMainTurnTitle(ctx, db.ReclaimMainTurnTitleParams{
			AttemptedAt: at, ThreadID: "T-a", TurnEntryID: entry, RetryBefore: before,
		})
		require.NoError(t, err)
		return n
	}
	finish := func(entry, status, title string) {
		require.NoError(t, s.Q.FinishMainTurnTitle(ctx, db.FinishMainTurnTitleParams{
			Status: status, Title: title, UpdatedAt: 5, ThreadID: "T-a", TurnEntryID: entry,
		}))
	}
	assert.Equal(t, int64(1), claim("e1", 10, 100))
	assert.Zero(t, claim("e1", 10, 101), "已有行不再认领")
	finish("e1", "failed", "")
	assert.Zero(t, reclaim("e1", 200, 100), "上次认领不早于 retry_before：不重试")
	assert.Equal(t, int64(1), reclaim("e1", 200, 150))
	assert.Zero(t, reclaim("e1", 201, 150), "同一轮并发的第二次认领看到新的 attempted_at")
	finish("e1", "ok", "旧回合")
	assert.Zero(t, reclaim("e1", 400, 10_000), "成功的不再认领")
	assert.Equal(t, int64(1), claim("e2", 20, 400))
	finish("e2", "ok", "新回合")
	assert.Equal(t, int64(1), claim("e3", 30, 400), "pending 不列出")

	n, err := s.Q.CountMainTurnTitleAttemptsSince(ctx, db.CountMainTurnTitleAttemptsSinceParams{BotID: "bot_primary", Since: 200})
	require.NoError(t, err)
	assert.Equal(t, int64(3), n)

	rows, err := s.Q.ListMainTurnTitles(ctx, db.ListMainTurnTitlesParams{ThreadID: "T-a", Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, []string{"新回合", "旧回合"}, []string{rows[0].Title, rows[1].Title})
	at, id := rows[0].TurnAt, rows[0].TurnEntryID
	rows, err = s.Q.ListMainTurnTitles(ctx, db.ListMainTurnTitlesParams{ThreadID: "T-a", BeforeAt: &at, BeforeID: &id, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "e1", rows[0].TurnEntryID)

	_, err = s.DB.ExecContext(ctx, `DELETE FROM threads WHERE id = 'T-a'`)
	require.NoError(t, err)
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM main_turn_titles`), "删线程级联删标题")
}
