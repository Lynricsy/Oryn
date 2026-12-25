package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 提问与自动消息的次序，在真实的控制面、orbd 与钉住的 omp 上验证：模型还在写回复时协调者插话，随后模型提问——提问不被取消；
// 主人「不回答」只结束这一问，agent 知道没有选择、接着干活；插话在下一批工具之后就读到，只有一次。
func TestRealOmpAutoSteerWaitsForAsk(t *testing.T) {
	r := newStopRig(t)
	call := func(name string, args any) map[string]any {
		b, _ := json.Marshal(args)
		return map[string]any{"name": name, "arguments": string(b)}
	}
	first := r.owner()
	r.llm.mu.Lock()
	r.llm.calls = map[string][]map[string]any{first: {
		call("ask", map[string]any{"html": `<form><fieldset><legend>选哪个</legend><label><input type="radio" name="x" value="jia" checked> 甲方案</label><label><input type="radio" name="x" value="yi"> 乙方案</label></fieldset></form>`}),
		call("bash", map[string]any{"command": "sleep 1"}),
	}}
	r.llm.mu.Unlock()
	r.running(first)
	second := r.auto(true)
	time.Sleep(300 * time.Millisecond)
	close(r.llm.gate(first))

	r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == "awaiting_input" })
	time.Sleep(time.Second)
	seen := func(name string) int { r.llm.mu.Lock(); defer r.llm.mu.Unlock(); return r.llm.seen[name] }
	assert.Zero(t, seen(second), "插话还没有交给模型")

	pending := r.srv.Threads.PendingRequests()[r.id]
	require.Len(t, pending, 1, "提问还挂着")
	var ask struct{ ID string }
	require.NoError(t, json.Unmarshal(pending[0], &ask))
	frame, _ := json.Marshal(map[string]any{"type": "extension_ui_response", "id": ask.ID, "cancelled": true, "timedOut": true})
	wait, err := r.srv.Threads.UIResponseKeyed(context.Background(), r.id, "decline-ask-0001", frame)
	require.NoError(t, err)
	require.NoError(t, wait(context.Background()))
	r.running(second)
	r.llm.mu.Lock()
	last := string(r.llm.last)
	r.llm.mu.Unlock()
	assert.Contains(t, last, "without answering it")
	assert.Contains(t, last, "选哪个: 甲方案", "预选的值照样列出")
	assert.NotContains(t, last, "interrupted by message")
	assert.Equal(t, 2, seen(first), "不等整轮结束：提问、跑命令之后就读到插话")
	close(r.llm.gate(second))
	r.idle()
	assert.Equal(t, 1, seen(second), "只交给模型一次")

	// 回合停下时还排着的插话照旧接着处理，不会一直等到主人下次发话
	third := r.owner()
	r.running(third)
	fourth := r.auto(true)
	time.Sleep(300 * time.Millisecond)
	require.NoError(t, r.srv.Threads.Abort(context.Background(), r.id))
	r.running(fourth)
	close(r.llm.gate(fourth))
	r.idle()
	assert.Equal(t, 1, seen(fourth))
}
