package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/agentcfg"
)

// 没写 baseUrl 的 typesafe：自动思考档的判断请求经出站代理发出，真实密钥只在控制面，orb 的配置与 agent 的环境变量里都没有。
// 判断服务报错或不应答时，回合用默认档照常完成。
func TestE2ETypesafeGatewayRealOmp(t *testing.T) {
	const key, prompt = "ts-real-key-0123456789abcdef", "重构这个仓库的并发模型并给出证明"
	omp := coretest.SharedNatives(t, coretest.PinnedOmp(t, "../.."))
	var mu sync.Mutex
	mode, judged, efforts := "", 0, []string{}
	// 每轮的任务文字不同：线程静止之后，omp 的后续请求（标题、建议）可能晚几毫秒才到，不能算进下一轮
	task := func(how string) string { return prompt + "（" + how + "）" }
	hang := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		how := mode
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/systemone":
			if strings.Contains(string(body), task(how)) {
				mu.Lock()
				judged++
				mu.Unlock()
			}
			assert.Equal(t, "Bearer "+key, r.Header.Get("Authorization"))
			switch how {
			case "报错":
				http.Error(w, `{"detail":"boom"}`, http.StatusBadRequest)
			case "不应答":
				select {
				case <-hang:
				case <-r.Context().Done():
				}
			default:
				_, _ = io.WriteString(w, `{"model":"jev-latest","answers":{"level":{"type":"choice","choice":"low","probabilities":{"low":1},"confidence":1}},"usage":{"input_tokens":5,"output_tokens":1}}`)
			}
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"jev-latest"}]}`)
		case "/c/v1/chat/completions":
			var req struct {
				Effort string `json:"reasoning_effort"`
			}
			_ = json.Unmarshal(body, &req)
			if strings.Contains(string(body), task(how)) { // 其余是 omp 探测模型能力的请求
				mu.Lock()
				efforts = append(efforts, req.Effort)
				mu.Unlock()
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`+"\n\ndata: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(func() { close(hang); up.CloseClientConnections(); up.Close() })
	official := agentcfg.BuiltinBaseURLs["typesafe"]
	agentcfg.BuiltinBaseURLs["typesafe"] = up.URL
	t.Cleanup(func() { agentcfg.BuiltinBaseURLs["typesafe"] = official })

	s := newStack(t, m9Idle)
	t.Setenv("ORYN_AGENT_BIN", egressPortOmp(t, omp))
	e := &m16Env{stack: s}
	e.raw(t, "PUT", "/api/v1/agent-config/files/models.yml", "providers:\n  typesafe:\n    apiKey: "+key+"\n  c:\n    baseUrl: "+up.URL+
		"/c/v1\n    apiKey: k-c\n    api: openai-completions\n    models: [{id: m, contextWindow: 200000, maxTokens: 1000, reasoning: true}]\n", 200)
	e.raw(t, "PUT", "/api/v1/agent-config/files/config.yml", "modelRoles:\n  default: c/m\n  judge: typesafe/jev-latest\ndefaultThinkingLevel: auto\n", 200)
	for _, how := range []string{"正常", "报错", "不应答"} {
		mu.Lock()
		mode, judged, efforts = how, 0, nil
		mu.Unlock()
		var out struct {
			Thread threadView `json:"thread"`
		}
		s.rest("POST", "/api/v1/threads", map[string]any{"prompt": task(how),
			"executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &out, 201)
		var v threadView
		start := time.Now()
		require.Eventually(t, func() bool {
			s.rest("GET", "/api/v1/threads/"+out.Thread.ID, nil, &v, 200)
			return v.State == "idle"
		}, 90*time.Second, 50*time.Millisecond, how)
		mu.Lock()
		assert.NotZero(t, judged, how)
		require.NotEmpty(t, efforts, how)
		t.Logf("%s：判断请求 %d 次，思考档 %q，%.1f 秒", how, judged, efforts, time.Since(start).Seconds())
		// 默认档不是 low：只有判断结果真的传回来才会用它
		assert.Equal(t, how == "正常", slices.Contains(efforts, "low"), how)
		mu.Unlock()

		home := filepath.Join(s.drv.Root, "orbs", v.OrbID, "home")
		for _, f := range []string{"agent-env", ".omp/agent/models.yml"} {
			b, err := os.ReadFile(filepath.Join(home, f))
			require.NoError(t, err)
			// 只报真假：失败信息里不能带出整份环境变量
			assert.False(t, strings.Contains(string(b), key), "%s 里有真实密钥", f)
		}
	}
}
