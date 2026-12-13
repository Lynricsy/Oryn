package gate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/memory"
)

// classifyTool 是测试用的 classify_action 精简版。
var classifyTool = ToolSpec{
	Name:        "classify_action",
	Description: "判定待审动作",
	Parameters: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"decision": map[string]any{"type": "string", "enum": []string{"ALLOW", "BLOCK"}},
			"reason":   map[string]any{"type": "string"},
		},
		"required": []string{"decision", "reason"},
	},
}

const wantArgs = `{"decision":"BLOCK","reason":"发给未授权的收件人"}`

// fakeUpstream 断言请求的方法、路径与请求体，回放 resp（各家真实格式）。
func fakeUpstream(t *testing.T, path string, check func(t *testing.T, r *http.Request, body map[string]any), resp string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s，应为 POST", r.Method)
		}
		if r.URL.Host != "" {
			t.Errorf("请求应为 origin-form，URL.Host = %q", r.URL.Host)
		}
		if r.URL.Path != path {
			t.Errorf("path = %q，应为 %q", r.URL.Path, path)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q", ct)
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.Unmarshal(b, &body); err != nil {
			t.Fatalf("请求体不是 JSON 对象：%v", err)
		}
		check(t, r, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, resp)
	})
}

// field 按路径取 JSON 值（对象键或数组下标的十进制字符串）。
func field(t *testing.T, v any, path ...string) any {
	t.Helper()
	for _, k := range path {
		switch x := v.(type) {
		case map[string]any:
			v = x[k]
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil {
				t.Fatalf("%v：%q 不是下标", path, k)
			}
			if i >= len(x) {
				t.Fatalf("%v：下标 %d 越界", path, i)
			}
			v = x[i]
		default:
			t.Fatalf("%v：%q 处不是对象或数组", path, k)
		}
	}
	return v
}

func eq(t *testing.T, got, want any, what string) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("%s = %s，应为 %s", what, g, w)
	}
}

func TestReviewFamilies(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		proto Protocol
		fam   apigen.MemoryFamily // 空 = 经 CallToolVia 显式指定协议
		path  string
		check func(t *testing.T, r *http.Request, body map[string]any)
		resp  string
	}{
		{
			name: "openai_chat", fam: apigen.MemoryFamilyOpenai, path: "/chat/completions",
			check: func(t *testing.T, _ *http.Request, b map[string]any) {
				eq(t, b["model"], "gpt-guard", "model")
				noTemperature(t, b)
				eq(t, field(t, b, "messages", "0"), map[string]any{"role": "system", "content": "SYS"}, "messages[0]")
				eq(t, field(t, b, "messages", "1"), map[string]any{"role": "user", "content": "USER"}, "messages[1]")
				eq(t, field(t, b, "tools", "0", "type"), "function", "tools[0].type")
				eq(t, field(t, b, "tools", "0", "function", "name"), "classify_action", "tools[0].function.name")
				eq(t, field(t, b, "tools", "0", "function", "parameters"), classifyTool.Parameters, "parameters")
				eq(t, b["tool_choice"], map[string]any{"type": "function", "function": map[string]any{"name": "classify_action"}}, "tool_choice")
			},
			resp: `{"id":"chatcmpl-1","object":"chat.completion","model":"gpt-guard","choices":[{"index":0,
				"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function",
				"function":{"name":"classify_action","arguments":` + quote(wantArgs) + `}}]},"finish_reason":"tool_calls"}],
				"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
		},
		{
			name: "anthropic_messages", fam: apigen.MemoryFamilyAnthropic, path: "/v1/messages",
			check: func(t *testing.T, r *http.Request, b map[string]any) {
				eq(t, r.Header.Get("Anthropic-Version"), anthropicVersion, "anthropic-version")
				eq(t, b["model"], "gpt-guard", "model")
				eq(t, b["max_tokens"], anthropicMaxTokens, "max_tokens")
				noTemperature(t, b)
				eq(t, b["system"], "SYS", "system")
				eq(t, b["messages"], []any{map[string]any{"role": "user", "content": "USER"}}, "messages")
				eq(t, field(t, b, "tools", "0", "name"), "classify_action", "tools[0].name")
				eq(t, field(t, b, "tools", "0", "input_schema"), classifyTool.Parameters, "input_schema")
				eq(t, b["tool_choice"], map[string]any{"type": "tool", "name": "classify_action"}, "tool_choice")
			},
			resp: `{"id":"msg_1","type":"message","role":"assistant","model":"claude-guard","content":[
				{"type":"text","text":"我来判定。"},
				{"type":"tool_use","id":"toolu_1","name":"classify_action","input":` + wantArgs + `}],
				"stop_reason":"tool_use","usage":{"input_tokens":10,"output_tokens":5}}`,
		},
		{
			name: "openai_responses", proto: ProtocolResponses, path: "/responses",
			check: func(t *testing.T, _ *http.Request, b map[string]any) {
				eq(t, b["model"], "gpt-guard", "model")
				noTemperature(t, b)
				eq(t, b["store"], false, "store")
				eq(t, b["instructions"], "SYS", "instructions")
				eq(t, b["input"], []any{map[string]any{"role": "user", "content": "USER"}}, "input")
				eq(t, field(t, b, "tools", "0", "type"), "function", "tools[0].type")
				eq(t, field(t, b, "tools", "0", "name"), "classify_action", "tools[0].name")
				eq(t, field(t, b, "tools", "0", "parameters"), classifyTool.Parameters, "parameters")
				eq(t, b["tool_choice"], map[string]any{"type": "function", "name": "classify_action"}, "tool_choice")
			},
			resp: `{"id":"resp_1","object":"response","status":"completed","model":"gpt-guard","output":[
				{"type":"reasoning","id":"rs_1","summary":[]},
				{"type":"function_call","id":"fc_1","call_id":"call_1","name":"classify_action","arguments":` + quote(wantArgs) + `,"status":"completed"}],
				"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}`,
		},
		{
			name: "gemini", fam: apigen.MemoryFamilyGemini, path: "/v1beta/models/gpt-guard:generateContent",
			check: func(t *testing.T, _ *http.Request, b map[string]any) {
				if _, ok := b["model"]; ok {
					t.Error("gemini 的模型名在路径里，请求体不应带 model")
				}
				eq(t, b["systemInstruction"], map[string]any{"parts": []any{map[string]any{"text": "SYS"}}}, "systemInstruction")
				eq(t, b["contents"], []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "USER"}}}}, "contents")
				eq(t, field(t, b, "tools", "0", "functionDeclarations", "0", "name"), "classify_action", "functionDeclarations[0].name")
				eq(t, field(t, b, "tools", "0", "functionDeclarations", "0", "parameters"), classifyTool.Parameters, "parameters")
				eq(t, b["toolConfig"], map[string]any{"functionCallingConfig": map[string]any{
					"mode": "ANY", "allowedFunctionNames": []string{"classify_action"}}}, "toolConfig")
				if _, ok := b["generationConfig"]; ok {
					t.Error("不应设 generationConfig（不改温度）")
				}
			},
			resp: `{"candidates":[{"content":{"role":"model","parts":[
				{"functionCall":{"name":"classify_action","args":` + wantArgs + `}}]},
				"finishReason":"STOP","index":0}],
				"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15},"modelVersion":"gemini-guard"}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fwd := fakeUpstream(t, tc.path, tc.check, tc.resp)
			var got json.RawMessage
			var err error
			if tc.fam != "" {
				got, err = CallTool(ctx, memory.ModelUpstream{Family: tc.fam, Forward: fwd},
					"gpt-guard", "SYS", "USER", classifyTool, time.Second)
			} else {
				got, err = CallToolVia(ctx, fwd, tc.proto, "gpt-guard", "", "SYS", "USER", classifyTool, time.Second)
			}
			if err != nil {
				t.Fatalf("CallTool: %v", err)
			}
			var g, w map[string]any
			if err := json.Unmarshal(got, &g); err != nil {
				t.Fatalf("参数不是 JSON 对象：%s", got)
			}
			_ = json.Unmarshal([]byte(wantArgs), &w)
			eq(t, g, w, "工具参数")
		})
	}
}

func TestCallToolUpstreamError(t *testing.T) {
	fwd := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":{"message":"invalid key sk-secret-echo"}}`, http.StatusUnauthorized)
	})
	_, err := CallTool(context.Background(), memory.ModelUpstream{Family: apigen.MemoryFamilyOpenai, Forward: fwd},
		"m", "", "u", classifyTool, time.Second)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("err = %v，应报 HTTP 401", err)
	}
	if strings.Contains(err.Error(), "sk-secret-echo") {
		t.Errorf("错误不应带上游正文：%v", err)
	}
}

func TestCallToolNoToolCall(t *testing.T) {
	cases := map[string]struct {
		fam  apigen.MemoryFamily
		resp string
	}{
		"纯文本回答": {apigen.MemoryFamilyOpenai,
			`{"choices":[{"message":{"role":"assistant","content":"看起来没问题"},"finish_reason":"stop"}]}`},
		"调用了别的工具": {apigen.MemoryFamilyAnthropic,
			`{"content":[{"type":"tool_use","id":"t","name":"other_tool","input":{"decision":"ALLOW"}}]}`},
		"参数不是对象": {apigen.MemoryFamilyOpenai,
			`{"choices":[{"message":{"tool_calls":[{"type":"function","function":{"name":"classify_action","arguments":"ALLOW"}}]}}]}`},
		"没有候选": {apigen.MemoryFamilyGemini, `{"candidates":[]}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fwd := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tc.resp) })
			_, err := CallTool(context.Background(), memory.ModelUpstream{Family: tc.fam, Forward: fwd},
				"m", "s", "u", classifyTool, time.Second)
			if !errors.Is(err, ErrNoToolCall) {
				t.Fatalf("err = %v，应为 ErrNoToolCall", err)
			}
		})
	}
}

func TestCallToolTimeout(t *testing.T) {
	fwd := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		http.Error(w, "context done", http.StatusBadGateway)
	})
	start := time.Now()
	_, err := CallTool(context.Background(), memory.ModelUpstream{Family: apigen.MemoryFamilyGemini, Forward: fwd},
		"m", "s", "u", classifyTool, 20*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v，应为超时", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("超时后 %v 才返回", d)
	}
}

func TestCallToolResponseTooLarge(t *testing.T) {
	fwd := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"`))
		_, _ = w.Write([]byte(strings.Repeat("x", respMax)))
		_, _ = w.Write([]byte(`"}}]}`))
	})
	_, err := CallTool(context.Background(), memory.ModelUpstream{Family: apigen.MemoryFamilyOpenai, Forward: fwd},
		"m", "s", "u", classifyTool, time.Second)
	if err == nil || errors.Is(err, ErrNoToolCall) || !strings.Contains(err.Error(), "超过") {
		t.Fatalf("err = %v，应报响应超限", err)
	}
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// noTemperature 断言请求体没有 temperature：推理类模型拒绝非默认温度。
func noTemperature(t *testing.T, b map[string]any) {
	t.Helper()
	if _, ok := b["temperature"]; ok {
		t.Errorf("请求体不应带 temperature：%v", b["temperature"])
	}
}

func TestCallTextFamilies(t *testing.T) {
	ctx := context.Background()
	noTools := func(t *testing.T, b map[string]any) {
		t.Helper()
		for _, k := range []string{"tools", "tool_choice", "toolConfig"} {
			if _, ok := b[k]; ok {
				t.Errorf("第一阶段不应带 %s", k)
			}
		}
		noTemperature(t, b)
	}
	cases := []struct {
		name  string
		proto Protocol
		fam   apigen.MemoryFamily
		path  string
		check func(t *testing.T, r *http.Request, body map[string]any)
		resp  string
		want  string
	}{
		{
			name: "openai_chat", fam: apigen.MemoryFamilyOpenai, path: "/chat/completions",
			check: func(t *testing.T, _ *http.Request, b map[string]any) {
				noTools(t, b)
				eq(t, b["max_tokens"], textMaxTokens, "max_tokens")
				eq(t, field(t, b, "messages", "0"), map[string]any{"role": "system", "content": "SYS"}, "messages[0]")
				eq(t, field(t, b, "messages", "1"), map[string]any{"role": "user", "content": "USER"}, "messages[1]")
			},
			resp: `{"choices":[{"index":0,"message":{"role":"assistant","content":"low"},"finish_reason":"stop"}]}`,
			want: "low",
		},
		{
			name: "openai_chat_content_parts", fam: apigen.MemoryFamilyOpenai, path: "/chat/completions",
			check: func(t *testing.T, _ *http.Request, b map[string]any) { noTools(t, b) },
			resp:  `{"choices":[{"message":{"role":"assistant","content":[{"type":"text","text":" High\n"}]}}]}`,
			want:  "High",
		},
		{
			name: "anthropic_messages", fam: apigen.MemoryFamilyAnthropic, path: "/v1/messages",
			check: func(t *testing.T, r *http.Request, b map[string]any) {
				noTools(t, b)
				eq(t, r.Header.Get("Anthropic-Version"), anthropicVersion, "anthropic-version")
				eq(t, b["max_tokens"], textMaxTokens, "max_tokens")
				eq(t, b["system"], "SYS", "system")
				eq(t, b["messages"], []any{map[string]any{"role": "user", "content": "USER"}}, "messages")
			},
			resp: `{"type":"message","content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"hi"},{"type":"text","text":"gh"}]}`,
			want: "high",
		},
		{
			name: "openai_responses", proto: ProtocolResponses, path: "/responses",
			check: func(t *testing.T, _ *http.Request, b map[string]any) {
				noTools(t, b)
				eq(t, b["max_output_tokens"], responsesMinOutputTokens, "max_output_tokens")
				eq(t, b["instructions"], "SYS", "instructions")
				eq(t, b["input"], []any{map[string]any{"role": "user", "content": "USER"}}, "input")
			},
			resp: `{"output":[{"type":"reasoning","summary":[]},{"type":"message","role":"assistant",
				"content":[{"type":"output_text","text":"low"}]}]}`,
			want: "low",
		},
		{
			name: "gemini", fam: apigen.MemoryFamilyGemini, path: "/v1beta/models/gpt-guard:generateContent",
			check: func(t *testing.T, _ *http.Request, b map[string]any) {
				noTools(t, b)
				eq(t, b["generationConfig"], map[string]any{"maxOutputTokens": textMaxTokens}, "generationConfig")
				eq(t, b["systemInstruction"], map[string]any{"parts": []any{map[string]any{"text": "SYS"}}}, "systemInstruction")
				eq(t, b["contents"], []any{map[string]any{"role": "user", "parts": []any{map[string]any{"text": "USER"}}}}, "contents")
			},
			resp: `{"candidates":[{"content":{"role":"model","parts":[{"text":"thinking...","thought":true},{"text":"low"}]}}]}`,
			want: "low",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fwd := fakeUpstream(t, tc.path, tc.check, tc.resp)
			var got string
			var err error
			if tc.fam != "" {
				got, err = CallText(ctx, memory.ModelUpstream{Family: tc.fam, Forward: fwd}, "gpt-guard", "SYS", "USER", time.Second)
			} else {
				got, err = CallTextVia(ctx, fwd, tc.proto, "gpt-guard", "SYS", "USER", time.Second)
			}
			if err != nil || got != tc.want {
				t.Fatalf("CallText = %q, %v；应为 %q", got, err, tc.want)
			}
		})
	}
}

// TestCallTextSharesPrefix 断言两阶段的请求在系统提示与消息部分逐字节一致（前缀可命中缓存）。
func TestCallTextSharesPrefix(t *testing.T) {
	for _, p := range []Protocol{ProtocolChat, ProtocolResponses, ProtocolAnthropic, ProtocolGemini} {
		_, text, err := buildRequest(p, "m", "SYS", "USER", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, tool, err := buildRequest(p, "m", "SYS", "USER", &classifyTool, nil)
		if err != nil {
			t.Fatal(err)
		}
		var a, b map[string]any
		_ = json.Unmarshal(text, &a)
		_ = json.Unmarshal(tool, &b)
		for _, k := range []string{"messages", "system", "instructions", "input", "contents", "systemInstruction"} {
			eq(t, a[k], b[k], string(p)+"."+k)
		}
	}
}

func TestCallTextNoText(t *testing.T) {
	cases := map[string]struct {
		fam  apigen.MemoryFamily
		resp string
	}{
		"chat 空内容":       {apigen.MemoryFamilyOpenai, `{"choices":[{"message":{"role":"assistant","content":null}}]}`},
		"anthropic 只有思考": {apigen.MemoryFamilyAnthropic, `{"content":[{"type":"thinking","thinking":"..."}]}`},
		"gemini 没有候选":    {apigen.MemoryFamilyGemini, `{"candidates":[]}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			fwd := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tc.resp) })
			_, err := CallText(context.Background(), memory.ModelUpstream{Family: tc.fam, Forward: fwd}, "m", "s", "u", time.Second)
			if !errors.Is(err, ErrNoText) {
				t.Fatalf("err = %v，应为 ErrNoText", err)
			}
		})
	}
	fwd := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "x", http.StatusTooManyRequests) })
	if _, err := CallText(context.Background(), memory.ModelUpstream{Family: apigen.MemoryFamilyOpenai, Forward: fwd},
		"m", "s", "u", time.Second); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("err = %v，应报 HTTP 429", err)
	}
}
