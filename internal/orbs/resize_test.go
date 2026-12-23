package orbs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestResize(t *testing.T) {
	drv := newFakeDriver()
	drv.types = []apigen.OrbType{{Name: "small", Cpus: 2, MemoryMB: 4096}, {Name: "large", Cpus: 7.5, MemoryMB: 16384}}
	h := newHarness(t, drv, fakeSetup{upstream: "http://127.0.0.1:1"}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	orb, err := h.svc.Create(ctx, CreateParams{Provider: "local", Type: "small"})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)

	require.NoError(t, h.svc.Resize(ctx, orb.ID, "large"))
	got, err := h.svc.Get(ctx, orb.ID)
	require.NoError(t, err)
	assert.Equal(t, []any{"large", int64(8), int64(16384)}, []any{got.Type, got.Cpus, got.MemoryMb}, "规格随任务结算写回")
	assert.Equal(t, StateReady, got.State)

	drv.mu.Lock()
	drv.resizeErr = "docker: resize_busy: /tmp 已用的空间超过 2048 MiB"
	drv.mu.Unlock()
	err = h.svc.Resize(ctx, orb.ID, "small")
	assert.ErrorIs(t, err, ErrResizeBusy)
	got, err = h.svc.Get(ctx, orb.ID)
	require.NoError(t, err)
	assert.Equal(t, "large", got.Type, "失败时规格不变")
}

func TestCanResizeLive(t *testing.T) {
	const types = `[{"name":"small","cpus":2,"memoryMB":4096},{"name":"large","cpus":8,"memoryMB":16384},{"name":"free","cpus":0,"memoryMB":0},{"name":"dind","cpus":8,"memoryMB":16384,"features":["docker"]}]`
	yes := db.Provider{Capabilities: `{"freeze":true,"snapshot":true,"resize":true}`, OrbTypes: types}
	assert.True(t, CanResizeLive(yes, "small", "large"))
	for _, p := range [][2]string{{"small", "free"}, {"free", "small"}, {"small", "dind"}, {"small", "gone"}, {"gone", "small"}} {
		assert.False(t, CanResizeLive(yes, p[0], p[1]), "%v", p)
	}
	old := db.Provider{Capabilities: `{"freeze":true,"snapshot":true}`, OrbTypes: types}
	assert.False(t, CanResizeLive(old, "small", "large"), "旧 provider 不认识 resize")
}
