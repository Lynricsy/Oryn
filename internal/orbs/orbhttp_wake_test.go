package orbs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
