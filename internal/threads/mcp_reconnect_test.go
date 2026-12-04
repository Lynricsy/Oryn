package threads

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// M43 Step 7（R8）：授权完成后只给引用该路由键的 orb 上、agent 正在运行的线程逐个服务器发 mcp_action reconnect；
// 不在名单里的 orb、agent 没起的线程都不发（也不唤醒）。
func TestReconnectMCP(t *testing.T) {
	f := newFixture(t, Config{CallTimeout: 50 * time.Millisecond})
	orbA, orbB, orbC := f.orb("ready"), f.orb("ready"), f.orb("ready")
	thA, thB := f.thread(orbA, StateIdle), f.thread(orbB, StateIdle)
	_ = f.thread(orbC, StateIdle) // agent 没起
	a, b := fakeAgent(16), fakeAgent(16)
	attach(thA, a, apigen.AgentStatusReady)
	attach(thB, b, apigen.AgentStatusReady)

	f.s.ReconnectMCP(map[string][]string{orbA: {"linear", "lin"}, orbC: {"linear"}})

	var got []string
	assert.Eventually(t, func() bool {
		got = append(got, sent(a)...)
		return len(got) >= 2
	}, 10*time.Second, 10*time.Millisecond)
	joined := strings.Join(got, "\n")
	assert.Contains(t, joined, `"action":"reconnect"`)
	assert.Contains(t, joined, `"name":"linear"`)
	assert.Contains(t, joined, `"type":"mcp_action"`)
	assert.Empty(t, sent(b), "不引用该路由键的 orb 不发")
}
