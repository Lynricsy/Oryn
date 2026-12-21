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

// 按 Bot 的 MCP 访问规则变更后只重连名单里的助手对话：同一协调宿主上不在名单里的助手对话、名单里但不是助手对话的线程都不发。
func TestReconnectAssistantMCP(t *testing.T) {
	f := newFixture(t, Config{CallTimeout: 50 * time.Millisecond})
	orb := f.orb("ready")
	thA, thB, thW := f.thread(orb, StateIdle), f.thread(orb, StateIdle), f.thread(orb, StateIdle)
	thA.kind, thB.kind = KindAssistant, KindAssistant
	a, b, w := fakeAgent(16), fakeAgent(16), fakeAgent(16)
	attach(thA, a, apigen.AgentStatusReady)
	attach(thB, b, apigen.AgentStatusReady)
	attach(thW, w, apigen.AgentStatusReady)

	f.s.ReconnectAssistantMCP(orb, map[string]bool{thA.id: true, thW.id: true}, []string{"mail"})

	var got []string
	assert.Eventually(t, func() bool {
		got = append(got, sent(a)...)
		return len(got) >= 1
	}, 10*time.Second, 10*time.Millisecond)
	assert.Contains(t, strings.Join(got, "\n"), `"name":"mail"`)
	assert.Never(t, func() bool { return len(sent(b)) > 0 }, 200*time.Millisecond, 10*time.Millisecond, "不在名单里的助手对话不发")
	assert.Empty(t, sent(w), "不是助手对话不发")
}
