package threads

import (
	"strings"
	"testing"
)

func BenchmarkAgentFrame(b *testing.B) {
	for _, tc := range []struct{ name, frame string }{
		{"Delta", `{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"text_delta","delta":"hello"}}`},
		{"MessageEnd", `{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"` + strings.Repeat("x", 8192) + `"}]}}`},
		{"ToolCallEnd", `{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","toolCall":{"name":"write","arguments":{"path":"a.ts","content":"` + strings.Repeat("x", 8192) + `"}}}}`},
		{"ToolStart", `{"type":"tool_execution_start","toolCallId":"c","toolName":"write","args":{"path":"a.ts","content":"` + strings.Repeat("x", 8192) + `"}}`},
	} {
		b.Run(tc.name, func(b *testing.B) {
			// 同一活动不触发 index.patch，隔离帧处理与数据库开销。
			s := Service{activity: map[string]string{"T": "a.ts"}}
			s.SetSink(nopSink{})
			th := &thread{id: "T", state: StateWorking, live: NewLive()}
			th.live.AgentReady()
			th.live.ApplyFrame(raw(`{"type":"agent_start"}`))
			th.live.ApplyFrame(raw(`{"type":"message_start","messageId":"m"}`))
			line := []byte(tc.frame)
			for b.Loop() {
				s.onFrame(b.Context(), th, "", line)
				th.live.openMessage = th.live.openMessage[:1]
			}
		})
	}
}
