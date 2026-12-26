package threads

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// liveFrame 返回快照里（在途帧或待答请求）第一条满足条件的帧。
func liveFrame(t *testing.T, g *tagFixture, match func(m map[string]any) bool) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, g.s.subscribe(context.Background(), g.th.id, func(s Snapshot, _ *thread) error {
		for _, f := range append(append([]json.RawMessage{}, s.Agent.Live...), s.Agent.PendingUI...) {
			var m map[string]any
			require.NoError(t, json.Unmarshal(f, &m))
			if out == nil && match(m) {
				out = m
			}
		}
		return nil
	}))
	require.NotNil(t, out)
	return out
}

func liveType(typ string) func(map[string]any) bool {
	return func(m map[string]any) bool { return m["type"] == typ }
}

// 刷新、重连、换设备都靠快照重放：重放的开始帧要带着当时的时刻，过多久重放都一样。
func TestReplayedFramesKeepTheirTime(t *testing.T) {
	g := newTagFixture(t)
	before := time.Now().UnixMilli()
	g.frame(`{"type":"message_start","messageId":"m1","message":{"role":"assistant","content":[]}}`)
	g.frame(`{"type":"message_update","messageId":"m1","assistantMessageEvent":{"type":"thinking_start","contentIndex":0}}`)
	g.frame(`{"type":"message_update","messageId":"m1","assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":"\"thinking_start\""}}`)
	g.frame(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{"command":"sleep 300 }"}}`)
	g.frame(`{"type":"tool_execution_update","toolCallId":"c1","toolName":"bash","partialResult":{}}`)
	g.frame(`{"type":"extension_ui_request","id":"q1","method":"select","title":"?","options":["a"],"timeout":60000}`)
	after := time.Now().UnixMilli()

	at := func(match func(map[string]any) bool) any { return liveFrame(t, g, match)["orynAt"] }
	event := func(typ string) func(map[string]any) bool {
		return func(m map[string]any) bool {
			ev, _ := m["assistantMessageEvent"].(map[string]any)
			return ev["type"] == typ
		}
	}
	matches := []func(map[string]any) bool{liveType("tool_execution_start"), liveType("extension_ui_request"), event("thinking_start")}
	first := make([]any, len(matches))
	for i, m := range matches {
		first[i] = at(m)
		ms, ok := first[i].(float64)
		require.True(t, ok, "帧上有时刻")
		assert.GreaterOrEqual(t, int64(ms), before)
		assert.LessOrEqual(t, int64(ms), after)
	}
	time.Sleep(5 * time.Millisecond)
	for i, m := range matches {
		assert.Equal(t, first[i], at(m), "晚些再重放仍是同一个时刻")
	}
	start := liveFrame(t, g, liveType("tool_execution_start"))
	assert.Equal(t, map[string]any{"command": "sleep 300 }"}, start["args"], "其余内容不变")
	assert.Nil(t, at(event("thinking_delta")), "增量帧不带")
	assert.Nil(t, at(liveType("tool_execution_update")))
}

// 控制面重启、断线丢帧后，补来的帧是之前发生的：收到的时刻不能当成它开始的时刻。
func TestCatchUpFramesCarryNoTime(t *testing.T) {
	g := newTagFixture(t)
	g.th.mu.Lock()
	g.th.unsynced = true
	g.th.mu.Unlock()
	g.frame(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{}}`)
	assert.NotContains(t, liveFrame(t, g, liveType("tool_execution_start")), "orynAt")
}
