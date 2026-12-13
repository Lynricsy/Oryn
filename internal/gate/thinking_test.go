package gate

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// thinkingUpstream 记下每次请求体；accept 返回 0 时回放各协议的工具调用响应，否则回该状态码。
func thinkingUpstream(t *testing.T, p Protocol, accept func(body map[string]any) int) (http.Handler, *[]map[string]any) {
	var seen []map[string]any
	resp := map[Protocol]string{
		ProtocolChat: `{"choices":[{"message":{"tool_calls":[{"function":{"name":"classify_action","arguments":` + quote(wantArgs) + `}}]}}]}`,
		ProtocolAnthropic: `{"content":[{"type":"thinking","thinking":"…"},{"type":"tool_use","name":"classify_action","input":` +
			wantArgs + `}]}`,
		ProtocolGemini: `{"candidates":[{"content":{"parts":[{"text":"…","thought":true},{"functionCall":{"name":"classify_action","args":` +
			wantArgs + `}}]}}]}`,
	}[p]
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(b, &body); err != nil {
			t.Fatalf("请求体不是 JSON 对象：%v", err)
		}
		seen = append(seen, body)
		if s := accept(body); s != 0 {
			w.WriteHeader(s)
			return
		}
		_, _ = io.WriteString(w, resp)
	}), &seen
}

func TestCallToolThinking(t *testing.T) {
	ok := func(map[string]any) int { return 0 }
	// rejectKey：请求体（或 generationConfig.thinkingConfig）带 key 时回 400
	rejectKey := func(key string) func(map[string]any) int {
		return func(b map[string]any) int {
			if _, has := b[key]; has {
				return http.StatusBadRequest
			}
			gc, _ := b["generationConfig"].(map[string]any)
			if tc, _ := gc["thinkingConfig"].(map[string]any); tc != nil {
				if _, has := tc[key]; has {
					return http.StatusBadRequest
				}
			}
			return 0
		}
	}
	cases := []struct {
		name   string
		proto  Protocol
		level  string
		accept func(map[string]any) int
		check  func(t *testing.T, seen []map[string]any)
	}{
		{
			name: "不指定档位不写思考参数", proto: ProtocolAnthropic, level: "", accept: ok,
			check: func(t *testing.T, seen []map[string]any) {
				eq(t, len(seen), 1, "尝试次数")
				eq(t, seen[0]["thinking"], nil, "thinking")
				eq(t, seen[0]["tool_choice"], map[string]any{"type": "tool", "name": "classify_action"}, "tool_choice")
			},
		},
		{
			name: "chat 的 off 写 none", proto: ProtocolChat, level: "off", accept: ok,
			check: func(t *testing.T, seen []map[string]any) {
				eq(t, seen[0]["reasoning_effort"], "none", "reasoning_effort")
			},
		},
		{
			name: "chat 的 max 写 xhigh", proto: ProtocolChat, level: "max", accept: ok,
			check: func(t *testing.T, seen []map[string]any) {
				eq(t, seen[0]["reasoning_effort"], "xhigh", "reasoning_effort")
			},
		},
		{
			name: "anthropic 先用 adaptive", proto: ProtocolAnthropic, level: "minimal", accept: ok,
			check: func(t *testing.T, seen []map[string]any) {
				eq(t, len(seen), 1, "尝试次数")
				eq(t, seen[0]["thinking"], map[string]any{"type": "adaptive"}, "thinking")
				eq(t, seen[0]["output_config"], map[string]any{"effort": "low"}, "output_config")
				eq(t, seen[0]["tool_choice"], map[string]any{"type": "auto"}, "tool_choice")
				eq(t, seen[0]["max_tokens"], anthropicMaxTokens+1024, "max_tokens")
			},
		},
		{
			name: "anthropic 不认 adaptive 时换 budget_tokens", proto: ProtocolAnthropic, level: "high", accept: rejectKey("output_config"),
			check: func(t *testing.T, seen []map[string]any) {
				eq(t, len(seen), 2, "尝试次数")
				eq(t, seen[1]["thinking"], map[string]any{"type": "enabled", "budget_tokens": 16384}, "thinking")
				eq(t, seen[1]["max_tokens"], anthropicMaxTokens+16384, "max_tokens")
				eq(t, seen[1]["tool_choice"], map[string]any{"type": "auto"}, "tool_choice")
			},
		},
		{
			name: "anthropic 关不掉思考时省略思考参数", proto: ProtocolAnthropic, level: "off", accept: rejectKey("thinking"),
			check: func(t *testing.T, seen []map[string]any) {
				eq(t, seen[0]["thinking"], map[string]any{"type": "disabled"}, "第一次的 thinking")
				eq(t, len(seen), 2, "尝试次数")
				eq(t, seen[1]["thinking"], nil, "第二次的 thinking")
				eq(t, seen[1]["tool_choice"], map[string]any{"type": "auto"}, "tool_choice")
			},
		},
		{
			name: "gemini 不认 thinkingLevel 时换 thinkingBudget", proto: ProtocolGemini, level: "xhigh", accept: rejectKey("thinkingLevel"),
			check: func(t *testing.T, seen []map[string]any) {
				eq(t, field(t, seen[0], "generationConfig", "thinkingConfig"), map[string]any{"thinkingLevel": "high"}, "第一次")
				eq(t, len(seen), 2, "尝试次数")
				eq(t, field(t, seen[1], "generationConfig", "thinkingConfig"), map[string]any{"thinkingBudget": 32768}, "第二次")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fwd, seen := thinkingUpstream(t, tc.proto, tc.accept)
			got, err := CallToolVia(context.Background(), fwd, tc.proto, "m", tc.level, "SYS", "USER", classifyTool, time.Second)
			if err != nil {
				t.Fatalf("CallToolVia: %v", err)
			}
			eq(t, json.RawMessage(got), json.RawMessage(wantArgs), "工具参数")
			tc.check(t, *seen)
		})
	}
}

// 所有写法都被拒时报最后一次的错误；非 400（限流等）不换写法。
func TestCallToolThinkingErrors(t *testing.T) {
	for _, tc := range []struct {
		status, attempts int
	}{{http.StatusBadRequest, 2}, {http.StatusTooManyRequests, 1}} {
		fwd, seen := thinkingUpstream(t, ProtocolAnthropic, func(map[string]any) int { return tc.status })
		_, err := CallToolVia(context.Background(), fwd, ProtocolAnthropic, "m", "high", "", "U", classifyTool, time.Second)
		if err == nil || !strings.Contains(err.Error(), "HTTP "+strconv.Itoa(tc.status)) {
			t.Fatalf("status %d: err = %v", tc.status, err)
		}
		eq(t, len(*seen), tc.attempts, "尝试次数")
	}
}
