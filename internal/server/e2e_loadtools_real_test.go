package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/config"
)

// 工作线程与全局助手加载工具组后，下一步的请求里就有新工具：提示缓存还热着时 Core 缺省把工具变化压到下次刷新。
func TestE2ELoadToolsNextStepRealOmp(t *testing.T) {
	t.Run("工作线程", func(t *testing.T) {
		r := newResendRig(t)
		testLoadToolsNextStep(t, r, "FAKE_MODEL_KEY", "views", "render_ui", r.create)
	})
	t.Run("全局助手", func(t *testing.T) {
		omp := coretest.PinnedOmp(t, "../..") // 协调宿主只认真的二进制
		s, _ := newM9Stack(t, func(c *config.Orynd) { c.Coordinator.OmpPath = omp })
		(&m16Env{stack: s}).raw(t, "PUT", "/api/v1/agent-config/files/config.yml", "modelRoles:\n  default: fake/fake-model\n", 200)
		r := &resendRig{stack: s}
		testLoadToolsNextStep(t, r, "k", "items", "item_list", func() {
			var env struct{ Thread threadView }
			r.rest("POST", "/api/v1/assistant/conversations", nil, &env, 201)
			r.id = env.Thread.ID
		})
	})
}

func testLoadToolsNextStep(t *testing.T, r *resendRig, apiKey, group, tool string, create func()) {
	t.Helper()
	var mu sync.Mutex
	var seen [][]string // 加载之后各请求声明的工具
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
			Tools []struct{ Function struct{ Name string } }
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		wanted, done := false, false
		for _, m := range body.Messages {
			if m.Role == "user" && strings.Contains(string(m.Content), "LOAD-IT") {
				wanted, done = true, false
			}
			done = done || m.Role == "tool"
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk := func(delta map[string]any, finish any) {
			b, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 0, "model": "m",
				"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
				"usage":   map[string]any{"prompt_tokens": 20000, "completion_tokens": 5, "total_tokens": 20005, "prompt_tokens_details": map[string]any{"cached_tokens": 18000}}})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		}
		defer func() { _, _ = io.WriteString(w, "data: [DONE]\n\n") }()
		if wanted && len(body.Tools) > 0 {
			var names []string
			for _, tl := range body.Tools {
				names = append(names, tl.Function.Name)
			}
			if done { // 加载之后的下一步；之前的带着历史里的同一条消息，也可能来自起标题这类旁路请求
				mu.Lock()
				seen = append(seen, names)
				mu.Unlock()
			} else {
				chunk(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_l", "type": "function",
					"function": map[string]any{"name": "load_tools", "arguments": `{"groups":["` + group + `"],"i":"x"}`}}}}, nil)
				chunk(map[string]any{}, "tool_calls")
				return
			}
		}
		chunk(map[string]any{"role": "assistant", "content": "done"}, "stop")
	}))
	t.Cleanup(srv.Close)
	(&m16Env{stack: r.stack}).raw(t, "PUT", "/api/v1/agent-config/files/models.yml", "providers:\n  fake:\n    baseUrl: "+srv.URL+
		"/v1\n    apiKey: "+apiKey+"\n    api: openai-completions\n    models:\n      - {id: fake-model, name: Fake, input: [text], contextWindow: 1000000, maxTokens: 1000}\n", 200)
	create()
	r.idle(r.id)
	_, ch := r.send("prompt", "load-tools-key", "LOAD-IT")
	require.True(t, r.reply(ch).Success)
	steps := func() [][]string { mu.Lock(); defer mu.Unlock(); return slices.Clone(seen) }
	require.Eventually(t, func() bool { return len(steps()) > 0 }, 60*time.Second, 20*time.Millisecond)
	r.idle(r.id)
	assert.Contains(t, steps()[0], tool, "加载后的下一步就能用")
}
