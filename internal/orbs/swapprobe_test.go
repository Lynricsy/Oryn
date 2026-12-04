package orbs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

// M37 S5：SwapProbe 只封装调用与特性检查：无 link → ErrOrbNotReady；hello 不含 swap-probe → ErrOrbdOutdated（不发请求）；
// 否则经 link 发 swap.probe，时限向上取整到秒随参数下发。
func TestSwapProbeCall(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	drv.features = []string{FeatureServices, FeaturePortal, FeatureSwapProbe}
	h := newHarness(t, drv, nil, nil)
	orb, _ := h.readyOrb(drv, "")
	o := drv.orbd(orb.ID)

	threads := []apigen.LinkCtlSwapProbeThread{{ThreadID: "T-a", SessionDir: "~/.oryn/threads/T-a", Cursors: []apigen.LinkCtlEntryCursor{{File: "s.jsonl", Offset: 12}}}}
	// 假 orbd 不认识 swap.probe：错误原样返回，请求已经送达。
	_, err := h.svc.SwapProbe(ctx, orb.ID, threads, 1500*time.Millisecond)
	var ce *link.CtlError
	require.ErrorAs(t, err, &ce)
	calls := o.callsOf("swap.probe")
	require.Len(t, calls, 1)
	var p apigen.LinkCtlSwapProbeParams
	require.NoError(t, json.Unmarshal(calls[0], &p))
	assert.Equal(t, threads, p.Threads)
	require.NotNil(t, p.TimeoutSeconds)
	assert.Equal(t, 2, *p.TimeoutSeconds)

	_, err = h.svc.SwapProbe(ctx, "orb-missing", threads, time.Minute)
	assert.ErrorIs(t, err, ErrOrbNotReady)

	drv.mu.Lock()
	drv.features = []string{FeatureServices, FeaturePortal}
	drv.mu.Unlock()
	oldOrb, _ := h.readyOrb(drv, "")
	_, err = h.svc.SwapProbe(ctx, oldOrb.ID, threads, time.Minute)
	assert.ErrorIs(t, err, ErrOrbdOutdated)
	assert.Empty(t, drv.orbd(oldOrb.ID).callsOf("swap.probe"))
}
