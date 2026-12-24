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
	assert.Equal(t, &ResizeError{Busy: true, Detail: "/tmp 已用的空间超过 2048 MiB"}, err)
	got, err = h.svc.Get(ctx, orb.ID)
	require.NoError(t, err)
	assert.Equal(t, "large", got.Type, "失败时规格不变")

	drv.mu.Lock()
	drv.resizeErr = "docker: resize_no_capacity: 宿主机只有 16 核，不够 24 核"
	drv.mu.Unlock()
	assert.Equal(t, &ResizeError{Detail: "宿主机只有 16 核，不够 24 核"}, h.svc.Resize(ctx, orb.ID, "small"))

	// 已经调整、只是规格没写进库：不能报成功，也不能报成 provider 失败（那表示配置没有变）
	drv.mu.Lock()
	drv.resizeErr = ""
	drv.mu.Unlock()
	_, err = h.st.DB.ExecContext(ctx, `CREATE TRIGGER fail_spec BEFORE UPDATE OF type ON orbs BEGIN SELECT RAISE(ABORT, 'disk I/O error'); END`)
	require.NoError(t, err)
	err = h.svc.Resize(ctx, orb.ID, "small")
	require.ErrorContains(t, err, "disk I/O error")
	var re *ResizeError
	assert.NotErrorAs(t, err, &re)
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
