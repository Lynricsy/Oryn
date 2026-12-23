package orbs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// reconnect 让假 orbd 断开后重连（restarted = 模拟 orbd 进程重启：hello 报未配置），等 onHello 处理完（发出 link_up）。
func (h *harness) reconnect(o *fakeOrbd, restarted bool) {
	h.t.Helper()
	ups := h.countEvents(o.orbID, EventLinkUp)
	o.disconnect()
	require.Eventually(h.t, func() bool { return !h.svc.Connected(o.orbID) }, 5*time.Second, 10*time.Millisecond)
	if restarted {
		o.mu.Lock()
		o.configured = new(false)
		o.mu.Unlock()
	}
	require.NoError(h.t, o.connect())
	require.Eventually(h.t, func() bool { return h.countEvents(o.orbID, EventLinkUp) > ups }, 10*time.Second, 10*time.Millisecond)
}

// 外部重启过的 orb 容器（宿主重启后手动 docker start）：orb 在库里仍是 ready，重连的 orbd 在 hello 里报未配置 →
// 退回 connecting、由这条 link 重跑 resume.run 再回 ready。orbd 只是断线重连（配置还在）时不重跑；新 orbd 首次接入
// （connecting 时报未配置）照常只跑 setup。
func TestOrbdRestartReconfigures(t *testing.T) {
	drv := newFakeDriver()
	drv.reportConfigured = true
	h := newHarness(t, drv, nil, nil)
	orb, err := h.svc.Create(context.Background(), CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)
	o := drv.orbd(orb.ID)
	assert.Equal(t, []string{"setup.run"}, o.methods())

	// 只是断线重连：不动状态、不重跑
	h.reconnect(o, false)
	assert.Equal(t, []string{"setup.run"}, o.methods())
	assert.Zero(t, countEvent(h.eventSeq(orb.ID), "ready>connecting"))

	// orbd 进程重启过
	h.reconnect(o, true)
	h.waitState(orb.ID, StateReady, 5*time.Second)
	assert.Equal(t, []string{"setup.run", "resume.run"}, o.methods())
	seq := h.eventSeq(orb.ID)
	assert.Equal(t, []string{"ready>connecting", "connecting>resuming", "resuming>ready"}, seq[len(seq)-3:])
	evs, err := h.st.Q.ListOrbEvents(context.Background(), orb.ID)
	require.NoError(t, err)
	var detail map[string]any
	for _, e := range evs {
		if e.FromState == StateReady && e.ToState == StateConnecting {
			require.NoError(t, json.Unmarshal([]byte(e.Detail), &detail))
		}
	}
	assert.Equal(t, unconfiguredReason, detail["reason"])

	// resume 之后 orbd 已配置：再断线重连不再重跑
	h.reconnect(o, false)
	assert.Equal(t, []string{"setup.run", "resume.run"}, o.methods())
	assert.Equal(t, 1, countEvent(h.eventSeq(orb.ID), "ready>connecting"))
}

// 旧 orbd（hello 不带 configured）重连：行为不变，ready 的 orb 不重跑 resume。
func TestOldOrbdReconnectKeepsReady(t *testing.T) {
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	orb, err := h.svc.Create(context.Background(), CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)
	o := drv.orbd(orb.ID)

	h.reconnect(o, false)
	assert.Equal(t, StateReady, h.waitState(orb.ID, StateReady, time.Second).State)
	assert.Equal(t, []string{"setup.run"}, o.methods())
	assert.Zero(t, countEvent(h.eventSeq(orb.ID), "ready>connecting"))
}

func countEvent(seq []string, ev string) int {
	n := 0
	for _, e := range seq {
		if e == ev {
			n++
		}
	}
	return n
}
