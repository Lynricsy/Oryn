package coordhost

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 真 Core 通过协调宿主的出站流完成一次 read 和 Spotlight 排名。测试上游只在回环监听，不接触订阅或外网。
func TestRealOmpSpotlight(t *testing.T) {
	t.Run("managed", func(t *testing.T) { realSpotlight(t, true) })
	t.Run("unranked", func(t *testing.T) { realSpotlight(t, false) })
}

func realSpotlight(t *testing.T, managed bool) {
	omp := realOmpPath(t)
	if _, err := os.Stat(omp); err != nil {
		t.Skipf("real omp unavailable: %v", err)
	}
	e := newEnv(t, func(c *Config) { c.OmpPath = omp; c.VerifyOmp = true })
	succeeded(t, e.runJob("spawn", map[string]any{}), e.h)
	e.hello()
	ctl := e.ctl()
	e.f.ctls <- ctl
	var turns, ranked atomic.Int32
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/llm/stencil/v1/spotlight":
			assert.Equal(t, "Bearer oryn-managed-stencil", r.Header.Get("Authorization"))
			if r.Method == http.MethodGet {
				w.WriteHeader(204)
				return
			}
			var body struct{ Items []string }
			if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&body)) || !assert.NotEmpty(t, body.Items) {
				w.WriteHeader(400)
				return
			}
			scores := make([]float64, len(body.Items))
			for i, line := range body.Items {
				if strings.Contains(line, "target-127") {
					scores[i] = 1
					ranked.Add(1)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"answers": map[string]any{"line": map[string]any{"scores": scores}}})
		case "/llm/fake/v1/chat/completions":
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			delta := map[string]any{"role": "assistant", "content": "done"}
			finish := "stop"
			if turns.Add(1) == 1 {
				delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "call_read", "type": "function", "function": map[string]any{"name": "read", "arguments": `{"path":"~/.omp/agent/sample.log","i":"Locate target"}`}}}}
				finish = "tool_calls"
			}
			for _, choice := range []any{map[string]any{"index": 0, "delta": delta}, map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}} {
				b, _ := json.Marshal(map[string]any{"id": "c1", "object": "chat.completion.chunk", "created": 0, "model": "fake-model", "choices": []any{choice}})
				_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
			}
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	})}
	go func() { _ = srv.Serve(e.f.egress) }()
	t.Cleanup(func() { _ = srv.Close() })
	var sample strings.Builder
	for i := range 260 {
		fmt.Fprintf(&sample, "target-%d data about a row in storage\n", i)
	}
	models := fmt.Sprintf(`providers:
  fake:
    baseUrl: http://127.0.0.1:%[1]d/llm/fake/v1
    apiKey: oryn-ph-test
    api: openai-completions
    models: [{id: fake-model, name: Fake, reasoning: false, input: [text], contextWindow: 32000, maxTokens: 1000}]
`, e.cfg.EgressPort)
	if managed {
		models += fmt.Sprintf(`  stencil:
    baseUrl: http://127.0.0.1:%d/llm/stencil
    apiKey: oryn-managed-stencil
    transport: pi-native
`, e.cfg.EgressPort)
	}
	a, _ := e.startCoordinatorAgent(map[string]string{
		"models.yml": models, "sample.log": sample.String(),
		"config.yml": "spotlight: {experiment: {enabled: true, holdout: 0, scoreFree: 0}}\n",
	}, "You are the Oryn coordinator in a test.\nReply briefly.", []apigen.OmpFrame{
		{"type": "open_session", "sessionDir": "~/.oryn/threads/" + coordThread, "provider": "fake", "modelId": "fake-model"},
		{"type": "set_event_filter", "events": nil, "messageUpdates": "delta"},
	})
	a.send(map[string]any{"id": "p1", "type": "prompt", "message": "Locate target."})
	frames := a.until("agent_end", typeIs("agent_end"))
	var spill string
	for _, frame := range frames {
		if frame["type"] != "tool_execution_end" {
			continue
		}
		result, _ := frame["result"].(map[string]any)
		details, _ := result["details"].(map[string]any)
		trace, _ := details["spotlight"].(map[string]any)
		original, _ := trace["original"].(map[string]any)
		require.NotEmpty(t, original, "read trace: %.700v", result)
		assert.Contains(t, original["url"], "local://")
		spill = strings.TrimPrefix(fmt.Sprint(original["url"]), "local://")
		if managed {
			assert.Contains(t, original["heat"], "9")
			assert.Contains(t, fmt.Sprint(result["content"]), "target-127")
		} else {
			assert.Empty(t, original["heat"])
			assert.Positive(t, trace["savedTokens"])
		}
	}
	if managed {
		assert.Positive(t, ranked.Load(), "没有收到 read 结果的排名请求")
	} else {
		assert.Zero(t, ranked.Load())
	}
	assert.Equal(t, "done", lastAssistantText(frames))
	require.NotEmpty(t, spill)
	files, err := filepath.Glob(filepath.Join(e.h.homeDir(e.orbID), ".oryn", "threads", coordThread, "*.jsonl"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	p := apigen.LinkCtlSpotlightReadParams{ThreadID: coordThread, Session: strings.TrimSuffix(filepath.Base(files[0]), ".jsonl"), Log: spill}
	var text apigen.SpotlightText
	require.NoError(t, ctl.Call(t.Context(), string(apigen.MethodSpotlightRead), p, &text))
	assert.False(t, text.Truncated)
	assert.Contains(t, text.Text, "target-0 data")
	assert.Contains(t, text.Text, "target-259 data")
}
