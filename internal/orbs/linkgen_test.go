package orbs

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// link_down 说的是断开的那条 link；重连之后 LinkGen 已经更大，消费方据此认出迟到的断开。通知处理器的 ctx 带所属 link 的代号。
func TestLinkEventsCarryGeneration(t *testing.T) {
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	var mu sync.Mutex
	var events []Event
	var from []uint64
	h.svc.Subscribe(func(e Event) {
		if e.Kind == EventLinkDown || e.Kind == EventLinkUp {
			mu.Lock()
			events = append(events, e)
			mu.Unlock()
		}
	})
	h.svc.HandleNotify("agent.status", func(ctx context.Context, _ string, _ json.RawMessage) {
		mu.Lock()
		from = append(from, LinkFrom(ctx))
		mu.Unlock()
	})
	count := func(n func() int) func() bool {
		return func() bool { mu.Lock(); defer mu.Unlock(); return n() >= 1 }
	}
	orb, ctl := h.readyOrb(drv, "")
	assert.Zero(t, h.svc.LinkGen("orb-none"))
	first := h.svc.LinkGen(orb.ID)
	require.NotZero(t, first)
	require.NoError(t, ctl.Notify("agent.status", map[string]any{}))
	require.Eventually(t, count(func() int { return len(from) }), 5*time.Second, 5*time.Millisecond)
	h.reconnect(drv.orbd(orb.ID), false)
	second := h.svc.LinkGen(orb.ID)
	assert.Greater(t, second, first)

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []uint64{first}, from)
	var got [][2]any
	for _, e := range events {
		got = append(got, [2]any{e.Kind, e.Link})
	}
	assert.Equal(t, [][2]any{{EventLinkUp, first}, {EventLinkDown, first}, {EventLinkUp, second}}, got)
}
