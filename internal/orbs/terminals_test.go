package orbs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/Lynricsy/Oryn/internal/config"
)

// 终端里还有程序在跑时，人离开多久都不冻结；程序结束后重新计时，到点照常冻结。只在有变化时推送。
func TestRunningTerminalProgramsKeepTheOrbAwake(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, func(c *Config) {
		c.Idle = config.Idle{AgentIdle: config.Duration(5 * time.Minute), UserIdle: config.Duration(20 * time.Minute), StopAfterFrozen: config.Duration(time.Hour)}
	})
	clock := time.Now()
	b.svc.now = func() time.Time { return clock }
	left := clock.Add(-time.Hour).UnixMilli()
	busy, open := b.orb(StateReady, left), b.orb(StateReady, left)
	lb, lo := &orbLink{orbID: busy.ID}, &orbLink{orbID: open.ID}
	b.svc.mu.Lock()
	b.svc.links[busy.ID], b.svc.links[open.ID] = lb, lo
	b.svc.mu.Unlock()
	t.Cleanup(func() { // 假 link 没有会话，关闭服务前撤掉
		b.svc.mu.Lock()
		clear(b.svc.links)
		b.svc.mu.Unlock()
	})
	pushed := 0
	b.svc.Subscribe(func(ev Event) {
		if ev.Kind == EventPressure && ev.OrbID == busy.ID {
			pushed++
		}
	})

	for range 3 {
		clock = clock.Add(time.Hour)
		b.svc.setTerminals(ctx, lb, []string{"make"})
		b.svc.setTerminals(ctx, lo, nil)
		b.svc.EvaluateIdle(ctx)
		assert.Equal(t, StateReady, b.state(busy.ID))
	}
	assert.Equal(t, []string{"make"}, b.svc.Terminals(busy.ID))
	assert.Equal(t, 1, pushed)
	assert.Equal(t, StateFreezing, b.state(open.ID), "只开着终端的照常休眠")

	b.svc.setTerminals(ctx, lb, nil)
	assert.Empty(t, b.svc.Terminals(busy.ID))
	b.svc.EvaluateIdle(ctx)
	assert.Equal(t, StateReady, b.state(busy.ID), "程序刚结束")
	clock = clock.Add(6 * time.Minute)
	b.svc.EvaluateIdle(ctx)
	assert.Equal(t, StateFreezing, b.state(busy.ID))
}
