package orbs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// swapOp 直接写一条未结束的搬迁（M37；受理与状态机在 internal/threads）。
func (b *bare) swapOp(from, to, stage string) string {
	b.t.Helper()
	id, snap := ids.New("swp"), ids.Snapshot()
	p := db.CreateSwapOpParams{ID: id, Kind: "snapshot", Stage: stage, FromOrbID: &from, SnapshotID: &snap, TargetProvider: b.provID,
		TargetType: "large", RequestedBy: "owner", Now: 1}
	if to != "" {
		p.ToOrbID = &to
	}
	require.NoError(b.t, b.st.Q.CreateSwapOp(context.Background(), p))
	return id
}

// CreateParams.SwapOp：目标 orb 与 swap_ops.to_orb_id 同一事务写入；搬迁已结束时不建 orb。
func TestSwapCreateRecordsTarget(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, func(c *Config) { c.Defaults.Type = "small" })
	src := b.orb(StateFrozen, 1)
	op := b.swapOp(src.ID, "", "create_orb")
	snap := ids.Snapshot()
	orb, err := b.svc.Create(ctx, CreateParams{Type: "large", SnapshotOf: src.ID, SnapshotID: snap, SwapOp: op})
	require.NoError(t, err)
	row, err := b.st.Q.GetSwapOp(ctx, op)
	require.NoError(t, err)
	require.NotNil(t, row.ToOrbID)
	assert.Equal(t, orb.ID, *row.ToOrbID)
	assert.Equal(t, "large", orb.Type)

	msg := "x"
	n, err := b.st.Q.FinishSwapOp(ctx, db.FinishSwapOpParams{ID: op, FromStage: "create_orb", Stage: "failed", Error: &msg, Now: 2})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	var before int
	require.NoError(t, b.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM orbs`).Scan(&before))
	_, err = b.svc.Create(ctx, CreateParams{Type: "large", SnapshotOf: src.ID, SnapshotID: ids.Snapshot(), SwapOp: op})
	require.ErrorIs(t, err, ErrInvalidState, "搬迁已结束：不建没人跟踪的目标 orb")
	var after int
	require.NoError(t, b.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM orbs`).Scan(&after))
	assert.Equal(t, before, after, "orb 行随事务回滚")
}

// 在途搬迁的来源与目标不参与空闲评估；手动暂停与删除被 ErrSwapping 挡住，搬迁自己回收目标用的 DeleteUnused 不受影响。
func TestSwapIdleSkipAndGates(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, func(c *Config) {
		c.Idle = config.Idle{AgentIdle: config.Duration(time.Millisecond), UserIdle: config.Duration(time.Millisecond), StopAfterFrozen: config.Duration(time.Millisecond)}
	})
	old := time.Now().Add(-time.Hour).UnixMilli()
	plain := b.orb(StateReady, old)
	from := b.orb(StateReady, old)
	to := b.orb(StateReady, old)
	frozenFrom := b.orb(StateFrozen, old)
	b.swapOp(from.ID, to.ID, "probe")
	b.swapOp(frozenFrom.ID, "", "snapshot")

	b.svc.EvaluateIdle(ctx)
	assert.Equal(t, StateFreezing, b.state(plain.ID), "对照：阈值在生效")
	assert.Equal(t, StateReady, b.state(from.ID), "来源不冻结")
	assert.Equal(t, StateReady, b.state(to.ID), "目标不冻结")
	assert.Equal(t, StateFrozen, b.state(frozenFrom.ID), "冻结的来源不因冻结过久停机")

	for _, id := range []string{from.ID, to.ID} {
		assert.ErrorIs(t, b.svc.Pause(ctx, id, PauseFreeze), ErrSwapping)
		assert.ErrorIs(t, b.svc.Delete(ctx, id), ErrSwapping)
	}
	deleted, err := b.svc.DeleteUnused(ctx, to.ID, "")
	require.NoError(t, err)
	assert.True(t, deleted, "失败的搬迁回收目标 orb")
}
