package store

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// TestSwapOpsMigration 覆盖 0098：Down 删表删列、Up 重建（up / down / up 往返，带数据）；已有线程的 startup_after 默认 0；
// 一台 orb 同时至多一个未结束的搬迁（来源、目标各一条部分唯一索引）；阶段按期望值条件推进；改绑 CAS；
// ThreadSwappedAway 只认已完成搬迁的来源；保留期到期列表与 MarkFromReleased；删搬迁级联删线程清单。
func TestSwapOpsMigration(t *testing.T) {
	ctx := context.Background()
	s := openTemp(t, t.TempDir())
	p := githubProvider(t, s)
	exec := func(q string, args ...any) error {
		_, err := s.DB.ExecContext(ctx, q, args...)
		return err
	}
	schema := func() (tables, cols int) {
		return queryInt(ctx, t, s, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('swap_ops', 'swap_op_threads')`),
			queryInt(ctx, t, s, `SELECT COUNT(*) FROM pragma_table_info('threads') WHERE name = 'startup_after'`)
	}

	downTo(ctx, t, p, 97)
	tables, cols := schema()
	assert.Zero(t, tables+cols, "Down 删掉两张表与 startup_after")
	require.NoError(t, exec(`INSERT INTO providers (id, name, token_hash, created_at) VALUES ('prov_1', 'p', 'h', 1)`))
	for _, id := range []string{"orb-a", "orb-b", "orb-c"} {
		require.NoError(t, exec(`INSERT INTO orbs (id, provider_id, type, cpus, memory_mb, image, state, state_changed_at, token_hash, created_at)
			VALUES (?, 'prov_1', 'small', 1, 1, '', 'ready', 1, ?, 1)`, id, "t-"+id))
	}
	require.NoError(t, exec(`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind, orb_id)
		VALUES ('T-1', 'auto', 'idle', 0, 'd', 1, 1, 'work', 'orb-a')`))
	_, err := p.Up(ctx)
	require.NoError(t, err)
	tables, cols = schema()
	assert.Equal(t, 3, tables+cols)
	th, err := s.Q.GetThread(ctx, "T-1")
	require.NoError(t, err)
	assert.Zero(t, th.StartupAfter, "已有线程的 startup_after 默认 0")
	for _, q := range []string{
		`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind, orb_id, archived_at)
			VALUES ('T-2', 'auto', 'idle', 0, 'd', 2, 2, 'work', 'orb-a', 5)`,
		`INSERT INTO threads (id, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind, orb_id)
			VALUES ('T-3', 'auto', 'idle', 0, 'd', 3, 3, 'work', 'orb-c')`,
	} {
		require.NoError(t, exec(q))
	}
	str := func(v string) *string { return &v }
	create := func(id, from string, to *string) error {
		return s.Q.CreateSwapOp(ctx, db.CreateSwapOpParams{ID: id, Kind: "snapshot", Stage: "quiesce", FromOrbID: str(from), ToOrbID: to,
			SnapshotID: str("snap-" + id), TargetProvider: "prov_1", TargetType: "large", RequestedBy: "owner", Now: 10})
	}
	require.NoError(t, create("swp_1", "orb-a", nil))
	require.Error(t, create("swp_dup", "orb-a", nil), "同一来源同时两个未结束的搬迁")
	n, err := s.Q.SetSwapOpToOrb(ctx, db.SetSwapOpToOrbParams{ID: "swp_1", ToOrbID: "orb-b", Now: 11})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	require.Error(t, create("swp_dup", "orb-c", str("orb-b")), "同一目标同时两个未结束的搬迁")

	op, err := s.Q.GetActiveSwapOpByOrb(ctx, "orb-b")
	require.NoError(t, err)
	assert.Equal(t, "swp_1", op.ID, "按目标也能查到")
	_, err = s.Q.GetActiveSwapOpByOrb(ctx, "orb-c")
	require.ErrorIs(t, err, sql.ErrNoRows)
	active, err := s.Q.ListSwapOrbIDsActive(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"orb-a", "orb-b"}, active)

	for _, th := range []string{"T-1", "T-2", "T-1"} {
		require.NoError(t, s.Q.AddSwapOpThread(ctx, db.AddSwapOpThreadParams{OpID: "swp_1", ThreadID: th}), "重复加入幂等")
	}
	listed, err := s.Q.ListSwapOpThreads(ctx, "swp_1")
	require.NoError(t, err)
	assert.Equal(t, []string{"T-1", "T-2"}, listed)

	n, err = s.Q.SetSwapOpStage(ctx, db.SetSwapOpStageParams{ID: "swp_1", FromStage: "snapshot", Stage: "create_orb", Now: 12})
	require.NoError(t, err)
	assert.Zero(t, n, "当前阶段不符时不推进")
	for _, step := range [][2]string{{"quiesce", "snapshot"}, {"snapshot", "create_orb"}, {"create_orb", "probe"}, {"probe", "rebind"}} {
		n, err = s.Q.SetSwapOpStage(ctx, db.SetSwapOpStageParams{ID: "swp_1", FromStage: step[0], Stage: step[1], Now: 12})
		require.NoError(t, err)
		assert.EqualValues(t, 1, n, step)
	}
	away := func(orb, thread string) bool {
		v, err := s.Q.ThreadSwappedAway(ctx, db.ThreadSwappedAwayParams{OrbID: orb, ThreadID: thread})
		require.NoError(t, err)
		return v
	}
	assert.False(t, away("orb-a", "T-1"), "未完成的搬迁不豁免")

	n, err = s.Q.RebindThreadsCAS(ctx, db.RebindThreadsCASParams{FromOrb: "orb-a", ToOrb: "orb-b", UpdatedAt: 13})
	require.NoError(t, err)
	assert.EqualValues(t, 2, n, "含已归档线程一起改绑")
	n, err = s.Q.RebindThreadsCAS(ctx, db.RebindThreadsCASParams{FromOrb: "orb-a", ToOrb: "orb-b", UpdatedAt: 13})
	require.NoError(t, err)
	assert.Zero(t, n, "来源上已没有线程")
	th, err = s.Q.GetThread(ctx, "T-2")
	require.NoError(t, err)
	require.NotNil(t, th.OrbID)
	assert.Equal(t, "orb-b", *th.OrbID)

	retain := int64(100)
	finish := db.FinishSwapOpParams{ID: "swp_1", FromStage: "rebind", Stage: "done", RetainUntil: &retain, Now: 14}
	n, err = s.Q.FinishSwapOp(ctx, finish)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = s.Q.FinishSwapOp(ctx, finish)
	require.NoError(t, err)
	assert.Zero(t, n, "已结束的搬迁不再改动")
	op, err = s.Q.GetSwapOp(ctx, "swp_1")
	require.NoError(t, err)
	require.NotNil(t, op.FinishedAt)
	assert.Equal(t, "done", op.Stage)
	assert.EqualValues(t, 14, *op.FinishedAt)

	assert.True(t, away("orb-a", "T-1"))
	assert.True(t, away("orb-a", "T-2"))
	assert.False(t, away("orb-a", "T-3"), "不在清单里的线程")
	assert.False(t, away("orb-b", "T-1"), "目标 orb 不豁免")
	_, err = s.Q.GetActiveSwapOpByOrb(ctx, "orb-a")
	require.ErrorIs(t, err, sql.ErrNoRows, "结束后不再占用")
	require.NoError(t, create("swp_2", "orb-c", nil), "结束的搬迁不占部分唯一索引")
	n, err = s.Q.FinishSwapOp(ctx, db.FinishSwapOpParams{ID: "swp_2", FromStage: "quiesce", Stage: "cancelled", Now: 15})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)

	expired, err := s.Q.ListExpiredRetainedOrbs(ctx, 99)
	require.NoError(t, err)
	assert.Empty(t, expired, "保留期内")
	expired, err = s.Q.ListExpiredRetainedOrbs(ctx, 100)
	require.NoError(t, err)
	require.Len(t, expired, 1, "只列已完成的搬迁")
	assert.Equal(t, "swp_1", expired[0].ID)
	n, err = s.Q.MarkFromReleased(ctx, db.MarkFromReleasedParams{ID: "swp_1", Now: 101})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	n, err = s.Q.MarkFromReleased(ctx, db.MarkFromReleasedParams{ID: "swp_1", Now: 102})
	require.NoError(t, err)
	assert.Zero(t, n)
	expired, err = s.Q.ListExpiredRetainedOrbs(ctx, 200)
	require.NoError(t, err)
	assert.Empty(t, expired)

	require.NoError(t, s.Q.SetThreadStartupHold(ctx, db.SetThreadStartupHoldParams{ID: "T-1", StartupFrames: []byte(`[{"type":"prompt"}]`), StartupAfter: 7}))
	th, err = s.Q.GetThread(ctx, "T-1")
	require.NoError(t, err)
	assert.EqualValues(t, 7, th.StartupAfter)
	assert.JSONEq(t, `[{"type":"prompt"}]`, string(th.StartupFrames))

	require.NoError(t, exec(`DELETE FROM swap_ops WHERE id = 'swp_1'`))
	assert.Zero(t, queryInt(ctx, t, s, `SELECT COUNT(*) FROM swap_op_threads WHERE op_id = 'swp_1'`), "删搬迁级联删线程清单")

	// 带数据再往返一次。
	downTo(ctx, t, p, 97)
	tables, cols = schema()
	assert.Zero(t, tables+cols)
	_, err = p.Up(ctx)
	require.NoError(t, err)
	tables, cols = schema()
	assert.Equal(t, 3, tables+cols)
}
