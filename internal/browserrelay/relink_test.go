package browserrelay

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/orbs"
)

// C4：同一 orb 的重连合并（进行中再来的只补一轮），全局同时恢复的 orb 不超过 maxConcurrentRelinks。
func TestOrbLinkUpRelinkCoalescedAndBounded(t *testing.T) {
	svc, _, _, _, _, _, _ := newTestEnv(t)
	release := make(chan struct{})
	var mu sync.Mutex
	inflight, peak := 0, 0
	rounds := map[string]int{}
	svc.hookRelink = func(orbID string) {
		mu.Lock()
		inflight++
		peak = max(peak, inflight)
		rounds[orbID]++
		mu.Unlock()
		<-release
		mu.Lock()
		inflight--
		mu.Unlock()
	}
	orbIDs := []string{"orb_a", "orb_b", "orb_c", "orb_d", "orb_e", "orb_f"}
	for range 5 {
		svc.OnOrbEvent(orbs.Event{Kind: orbs.EventLinkUp, OrbID: "orb_a"})
	}
	for _, id := range orbIDs[1:] {
		svc.OnOrbEvent(orbs.Event{Kind: orbs.EventLinkUp, OrbID: id})
	}
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return inflight == maxConcurrentRelinks
	}, 2*time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond) // 给超额的恢复一个机会（不应发生）
	mu.Lock()
	assert.Equal(t, maxConcurrentRelinks, peak, "全局并发有上限")
	mu.Unlock()

	close(release)
	require.Eventually(t, func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return len(svc.relinks) == 0
	}, 2*time.Second, 5*time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 2, rounds["orb_a"], "五次重连合并成一轮加补做的一轮")
	for _, id := range orbIDs[1:] {
		assert.Equal(t, 1, rounds[id], id)
	}
}
