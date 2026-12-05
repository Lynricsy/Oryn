package realtime_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// M48：attention.changed 发给全部私有连接、节流：间隔内的多次变化合并成间隔满时补发的一次；静下来之后的下一次立即发。
func TestAttentionChangedThrottled(t *testing.T) {
	e := newEnv(t)
	const every = 300 * time.Millisecond
	e.hub.AttentionEvery = every
	a := e.dial("dev_a")
	b := e.dial("dev_b")
	isAttn := func(m msg) bool { return m.Type == "attention.changed" }

	start := time.Now()
	e.hub.AttentionChanged()
	e.hub.AttentionChanged()
	e.hub.AttentionChanged()
	for _, c := range []*client{a, b} {
		assert.JSONEq(t, `{"type":"attention.changed"}`, string(c.next(isAttn).raw), "无载荷")
	}
	assert.Less(t, time.Since(start), every, "第一次立即发")
	a.next(isAttn)
	assert.GreaterOrEqual(t, time.Since(start), every-20*time.Millisecond, "间隔内的变化在间隔满时补发")

	// 补发之后没有更多
	time.Sleep(2 * every)
	a.send(map[string]string{"type": "ping"})
	for _, m := range a.collect(func(m msg) bool { return m.Type == "pong" }) {
		assert.NotEqual(t, "attention.changed", m.Type, "合并成一次补发")
	}

	start = time.Now()
	e.hub.AttentionChanged()
	a.next(isAttn)
	assert.Less(t, time.Since(start), every, "静下来之后立即发")
}
