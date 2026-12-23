package orbs

import (
	"context"
	"errors"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// agent 代读：只在确要唤醒时问 admit，并发读取也只问一次；被拒绝时 orb 保持冻结。记 agent 活动，不记用户交互。
func TestEnsureUsableForAgent(t *testing.T) {
	drv := newFakeDriver()
	drv.features = []string{FeatureFS}
	h := newHarness(t, drv, fakeSetup{upstream: "http://127.0.0.1:1"}, nil)
	ctx := context.Background()
	orb, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)
	var asked atomic.Int32
	admit := func() error { asked.Add(1); return nil }

	require.NoError(t, h.svc.EnsureUsableForAgent(ctx, orb.ID, FeatureFS, time.Second, admit))
	assert.Zero(t, asked.Load(), "已在运行")
	cur, err := h.svc.Get(ctx, orb.ID)
	require.NoError(t, err)
	assert.NotNil(t, cur.LastAgentActivityAt, "读取期间不会被空闲冻结")

	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseFreeze))
	h.waitState(orb.ID, StateFrozen, 10*time.Second)
	denied := errors.New("denied")
	assert.Equal(t, denied, h.svc.EnsureUsableForAgent(ctx, orb.ID, FeatureFS, time.Second, func() error { return denied }))
	cur, err = h.svc.Get(ctx, orb.ID)
	require.NoError(t, err)
	assert.Equal(t, StateFrozen, cur.State)

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { assert.NoError(t, h.svc.EnsureUsableForAgent(ctx, orb.ID, FeatureFS, 10*time.Second, admit)) })
	}
	wg.Wait()
	assert.EqualValues(t, 1, asked.Load())

	// 正在冻结：等它停稳再唤醒，算一次；被拒绝就不唤醒
	asked.Store(0)
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseFreeze))
	err = h.svc.EnsureUsableForAgent(ctx, orb.ID, FeatureFS, 10*time.Second, func() error { asked.Add(1); return denied })
	assert.Equal(t, denied, err)
	assert.EqualValues(t, 1, asked.Load())
	h.waitState(orb.ID, StateFrozen, 10*time.Second)
	asked.Store(0)
	require.NoError(t, h.svc.EnsureUsableForAgent(ctx, orb.ID, FeatureFS, 10*time.Second, admit))
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseFreeze))
	require.NoError(t, h.svc.EnsureUsableForAgent(ctx, orb.ID, FeatureFS, 10*time.Second, admit))
	assert.EqualValues(t, 2, asked.Load())

	cur, err = h.svc.Get(ctx, orb.ID)
	require.NoError(t, err)
	assert.Nil(t, cur.LastUserInteractionAt)
}

// wake=true、wait=0（portal 单飞等待用它只发起唤醒）：发出唤醒后立即返回 ErrOrbNotReady，不进入复查循环。
func TestEnsureUsableWakeWithoutWait(t *testing.T) {
	drv := newFakeDriver()
	drv.features = []string{FeatureFS}
	h := newHarness(t, drv, fakeSetup{upstream: "http://127.0.0.1:1"}, nil)
	ctx := context.Background()
	orb, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)

	drv.mu.Lock()
	drv.noConnect = true
	drv.mu.Unlock()
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseFreeze))
	h.waitState(orb.ID, StateFrozen, 10*time.Second)

	assert.ErrorIs(t, h.svc.EnsureUsable(ctx, orb.ID, FeatureFS, true, 0), ErrOrbNotReady)
	cur, err := h.svc.Get(ctx, orb.ID)
	require.NoError(t, err)
	assert.NotEqual(t, StateFrozen, cur.State, "已发起唤醒")
	assert.NotNil(t, cur.LastUserInteractionAt, "已记用户交互")
}

// WakeIf：check 不同意就保持原样；同意才唤醒；主人停的与系统停的在事件里分得开。
func TestWakeIfAsksInsideTheTransition(t *testing.T) {
	b := newBare(t, nil)
	ctx := context.Background()
	orb := b.orb(StateFrozen, time.Now().UnixMilli())
	no := errors.New("no")
	require.ErrorIs(t, b.svc.WakeIf(ctx, orb.ID, func(*db.Queries) error { return no }), no)
	assert.Equal(t, StateFrozen, b.state(orb.ID))
	assert.Empty(t, b.pending(orb.ID))
	require.NoError(t, b.svc.WakeIf(ctx, orb.ID, func(*db.Queries) error { return nil }))
	assert.Equal(t, StateWaking, b.state(orb.ID))

	since := time.Now().Add(-time.Minute).UnixMilli()
	for byOwner, pause := range map[bool]func(context.Context, string, string) error{true: b.svc.PauseByOwner, false: b.svc.Pause} {
		o := b.orb(StateFrozen, time.Now().UnixMilli())
		require.NoError(t, pause(ctx, o.ID, PauseStop))
		got, err := b.st.Q.OrbPausedByOwnerSince(ctx, db.OrbPausedByOwnerSinceParams{OrbID: o.ID, Since: since})
		require.NoError(t, err)
		assert.Equal(t, byOwner, got)
	}
}
