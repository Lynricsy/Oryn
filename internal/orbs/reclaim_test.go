package orbs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// archiveRow 直接写一条工作区归档（M39；状态机在 internal/wsarchive）。
func (b *bare) archiveRow(id, orbID, purpose, state string) {
	b.t.Helper()
	_, err := b.st.DB.ExecContext(context.Background(), `INSERT INTO workspace_archives (id, orb_id, provider_id, type, purpose, state, started_at)
		VALUES (?, ?, ?, 'small', ?, ?, 1)`, id, orbID, b.provID, purpose, state)
	require.NoError(b.t, err)
}

// M39 S5：维护中（有 exporting / verifying 归档，不分用途）的 orb 不参与空闲评估；结束了的归档不再挡。
func TestReclaimIdleSkipsMaintenance(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, func(c *Config) {
		c.Idle = config.Idle{AgentIdle: config.Duration(time.Millisecond), UserIdle: config.Duration(time.Millisecond), StopAfterFrozen: config.Duration(time.Millisecond)}
	})
	old := time.Now().Add(-time.Hour).UnixMilli()
	plain := b.orb(StateReady, old)
	exporting := b.orb(StateReady, old)
	verifying := b.orb(StateReady, old)
	transfer := b.orb(StateReady, old)
	done := b.orb(StateReady, old)
	b.archiveRow("wsa_1", exporting.ID, "reclaim", "exporting")
	b.archiveRow("wsa_2", verifying.ID, "reclaim", "verifying")
	b.archiveRow("wsa_3", transfer.ID, "transfer", "exporting")
	b.archiveRow("wsa_4", done.ID, "reclaim", "failed")

	b.svc.EvaluateIdle(ctx)
	assert.Equal(t, StateFreezing, b.state(plain.ID), "对照：阈值在生效")
	assert.Equal(t, StateFreezing, b.state(done.ID), "失败的归档不再是维护标记")
	for _, o := range []db.Orb{exporting, verifying, transfer} {
		assert.Equal(t, StateReady, b.state(o.ID), "维护中的 orb 不冻结")
	}
}

// DeleteIf：check 在进入 deleting 的同一事务里求值，false 则不删；有专属归属的 orb 与在途搬迁的 orb 一律不删。
func TestReclaimDeleteIf(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, nil)
	o := b.orb(StateReady, 1)
	deleted, err := b.svc.DeleteIf(ctx, o.ID, func(q *db.Queries) (bool, error) {
		cur, err := q.GetOrb(ctx, o.ID)
		require.NoError(t, err)
		assert.Equal(t, StateReady, cur.State, "check 看到的是变化前的行")
		return false, nil
	})
	require.NoError(t, err)
	assert.False(t, deleted)
	assert.Equal(t, StateReady, b.state(o.ID))

	called := false
	deleted, err = b.svc.DeleteIf(ctx, o.ID, func(*db.Queries) (bool, error) { called = true; return true, nil })
	require.NoError(t, err)
	assert.True(t, deleted)
	assert.True(t, called)
	assert.Equal(t, StateDeleting, b.state(o.ID))
	b.waitBG()

	box := b.boxOrb(StateStopped, 1)
	deleted, err = b.svc.DeleteIf(ctx, box.ID, func(*db.Queries) (bool, error) { return true, nil })
	require.NoError(t, err)
	assert.False(t, deleted, "box 不删")
	sbx := b.sandboxOrb(StateStopped, 1)
	deleted, err = b.svc.DeleteIf(ctx, sbx.ID, func(*db.Queries) (bool, error) { return true, nil })
	require.NoError(t, err)
	assert.False(t, deleted, "沙箱不删")
	from := b.orb(StateStopped, 1)
	b.swapOp(from.ID, "", "quiesce")
	_, err = b.svc.DeleteIf(ctx, from.ID, func(*db.Queries) (bool, error) { return true, nil })
	assert.ErrorIs(t, err, ErrSwapping)
	assert.Equal(t, StateStopped, b.state(from.ID))
}
