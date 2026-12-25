package threads

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// runTool 让 agent 正在执行一个普通工具：这时的自动插话不会打断提问，直接写成 steer。
func runTool(f *fixture, th *thread) {
	f.frame(th, `{"type":"tool_execution_start","toolCallId":"run_1","toolName":"bash","args":{}}`)
}

// calls 让 agent 写完一条带这些工具调用（"id:名字"）的回复。
func (f *fixture) calls(th *thread, calls ...string) {
	parts := make([]string, len(calls))
	for i, c := range calls {
		id, name, _ := strings.Cut(c, ":")
		parts[i] = fmt.Sprintf(`{"type":"toolCall","id":%q,"name":%q,"arguments":{}}`, id, name)
	}
	f.frame(th, `{"type":"message_end","message":{"role":"assistant","content":[`+strings.Join(parts, ",")+`]}}`)
}

func (f *fixture) tool(th *thread, phase, call string) {
	id, name, _ := strings.Cut(call, ":")
	f.frame(th, fmt.Sprintf(`{"type":"tool_execution_%s","toolCallId":%q,"toolName":%q}`, phase, id, name))
}

// 协调者、别的线程发来的插话不取消提问：回复还在写、或提问正挂着时先排在后面，答完之后的下一批工具开始执行才提到前面。
func TestAutoSteerNeverInterruptsAsk(t *testing.T) {
	queued := `{"type":"queue_update","steering":[],"followUp":[{"id":"q1","text":"换个方向"}]}`
	promote := `"type":"promote_queued_message"`
	setup := func(t *testing.T) (*fixture, *thread, *agentConn) {
		f := newFixture(t, Config{})
		th, a := f.thread(f.orb("ready"), StateIdle), fakeAgent(64)
		attach(th, a, apigen.AgentStatusReady)
		f.respond(th, deliverTagged(t, f, th, a, AutoMessage{Text: "开始"}), true, `{"agentInvoked":true}`)
		f.frame(th, `{"type":"agent_start"}`)
		return f, th, a
	}
	steer := AutoMessage{Text: "换个方向", Steer: true}

	t.Run("回复还没写完，随后就提问", func(t *testing.T) {
		f, th, a := setup(t)
		cmd := deliverTagged(t, f, th, a, steer)
		assert.Contains(t, cmd, `"streamingBehavior":"followUp"`)
		f.frame(th, queued)
		f.calls(th, "a1:ask")
		f.tool(th, "start", "a1:ask")
		f.frame(th, `{"type":"extension_ui_request","id":"ui1","method":"form","html":"<form></form>"}`)
		assert.Empty(t, sentLike(a, promote), "提问挂着时不插话")
		f.tool(th, "end", "a1:ask")
		assert.Empty(t, sentLike(a, promote), "模型在写下一条回复，可能又是提问")
		f.calls(th, "b1:bash")
		f.tool(th, "start", "b1:bash")
		got := sentLike(a, promote)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "换个方向")
		f.tool(th, "start", "b2:read")
		assert.Empty(t, sentLike(a, promote), "只提一次")
	})
	t.Run("同一批里先跑别的工具", func(t *testing.T) {
		f, th, a := setup(t)
		f.calls(th, "b1:bash", "a1:ask")
		f.tool(th, "start", "b1:bash")
		assert.Contains(t, deliverTagged(t, f, th, a, steer), `"streamingBehavior":"followUp"`)
		f.frame(th, queued)
		assert.Empty(t, sentLike(a, promote))
	})
	t.Run("只在跑别的工具", func(t *testing.T) {
		f, th, a := setup(t)
		f.calls(th, "b1:bash")
		f.tool(th, "start", "b1:bash")
		assert.Contains(t, deliverTagged(t, f, th, a, steer), `"type":"steer"`)
	})
	t.Run("主人自己的插话照常打断", func(t *testing.T) {
		f, th, a := setup(t)
		f.calls(th, "a1:ask")
		f.tool(th, "start", "a1:ask")
		require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"steer","message":"选甲"}`), func(json.RawMessage) {}))
		assert.Len(t, sentLike(a, `"type":"steer"`), 1)
	})
}

// sentLike 取走已写给 agent 的命令，返回含 sub 的那些。
func sentLike(a *agentConn, sub string) []string {
	return slices.DeleteFunc(sent(a), func(c string) bool { return !strings.Contains(c, sub) })
}
