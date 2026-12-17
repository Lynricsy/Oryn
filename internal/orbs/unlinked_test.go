package orbs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/jobs"
)

// 宿主重启后容器不在：ready 的 orb 一直没有 link。巡检从首次观察起算，超过 ConnectTimeout 才 Revive；
// box、协调 orb、有未完成任务的 orb 不动。
func TestReviveUnlinkedReadyOrb(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, nil)
	clock := time.Now()
	b.svc.now = func() time.Time { return clock }

	lost := b.orb(StateReady, 1)
	box := b.boxOrb(StateReady, 1)
	coord := b.orb(StateReady, 1)
	_, err := b.st.DB.ExecContext(ctx, `UPDATE orbs SET coordinator = 1 WHERE id = ?`, coord.ID)
	require.NoError(t, err)
	snapping := b.orb(StateReady, 1)
	_, err = b.q.Enqueue(ctx, b.provID, snapping.ID, jobs.OpSnapshot, map[string]any{})
	require.NoError(t, err)

	b.svc.reviveUnlinked(ctx)
	assert.Equal(t, StateReady, b.state(lost.ID), "首次观察只起算")

	clock = clock.Add(b.svc.cfg.ConnectTimeout - time.Second)
	b.svc.reviveUnlinked(ctx)
	assert.Equal(t, StateReady, b.state(lost.ID), "未到 ConnectTimeout")

	clock = clock.Add(time.Second)
	b.svc.reviveUnlinked(ctx)
	assert.Equal(t, StateWaking, b.state(lost.ID))
	assert.Equal(t, []string{"spawn:"}, b.pending(lost.ID))
	for _, id := range []string{box.ID, coord.ID, snapping.ID} {
		assert.Equal(t, StateReady, b.state(id))
	}
	assert.Equal(t, []string{"snapshot:"}, b.pending(snapping.ID))
	assert.Empty(t, b.pending(box.ID))
	assert.Empty(t, b.pending(coord.ID))
}

// 两轮巡检之间连上又断开过（link 代变了）：从断开后的那一轮重新起算，不沿用旧的起点立即拉起。
func TestReviveUnlinkedRestartsAfterBriefLink(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, nil)
	clock := time.Now()
	b.svc.now = func() time.Time { return clock }
	orb := b.orb(StateReady, 1)

	b.svc.reviveUnlinked(ctx)
	// 下一轮之前短暂连上过：link 代前进（之后已断开，links 里没有它）
	b.svc.mu.Lock()
	b.svc.linkGen++
	b.svc.linkUps[orb.ID] = b.svc.linkGen
	b.svc.mu.Unlock()

	clock = clock.Add(b.svc.cfg.ConnectTimeout)
	b.svc.reviveUnlinked(ctx)
	assert.Equal(t, StateReady, b.state(orb.ID), "重新起算，未满 ConnectTimeout")
	assert.Empty(t, b.pending(orb.ID))

	clock = clock.Add(b.svc.cfg.ConnectTimeout)
	b.svc.reviveUnlinked(ctx)
	assert.Equal(t, StateWaking, b.state(orb.ID))
}
