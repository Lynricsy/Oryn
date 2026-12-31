package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 两个模型都开着预测。普通线程的预测作阳性对照；检查只发一次，不发预测、催结论或下一步。
func TestCrosscheckUsageRealOmp(t *testing.T) {
	for _, action := range []string{"pass", "stop", "skip", "partial", "first", "no-stream"} {
		t.Run(action, func(t *testing.T) {
			omp := coretest.SharedNatives(t, coretest.PinnedOmp(t, "../.."))
			s := newStack(t, m9Idle)
			t.Setenv("ORYN_AGENT_BIN", omp)
			var checks atomic.Int32
			var predicts atomic.Bool
			started, release, disconnected := make(chan struct{}), make(chan struct{}), make(chan struct{})
			marker := filepath.Join(t.TempDir(), "ran")
			model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Model    string
					Messages []struct{ Content json.RawMessage }
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) == 0 {
					w.WriteHeader(400)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				chunk := func(delta map[string]any, end any, tokens int) {
					b := map[string]any{"id": "c", "object": "chat.completion.chunk", "model": req.Model, "created": 1,
						"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": end}}}
					if tokens > 0 {
						b["usage"] = map[string]int{"prompt_tokens": 1000, "completion_tokens": tokens, "total_tokens": 1000 + tokens}
					}
					raw, _ := json.Marshal(b)
					fmt.Fprintf(w, "data: %s\n\n", raw)
					w.(http.Flusher).Flush()
				}
				delta := map[string]any{"role": "assistant", "content": "done"}
				finish := "stop"
				if req.Model == "checker" && checks.Add(1) == 1 {
					if action != "pass" && action != "no-stream" {
						tokens := 0
						if action == "partial" {
							tokens = 5
						}
						chunk(map[string]any{"role": "assistant", "content": "checking now\n"}, nil, tokens)
					}
					close(started)
					if action != "pass" {
						select {
						case <-r.Context().Done():
							close(disconnected)
							return
						case <-release:
						}
					}
					if action == "first" {
						chunk(map[string]any{"content": "late-verdict"}, nil, 5)
						<-r.Context().Done()
						close(disconnected)
						return
					}
					if action == "no-stream" {
						// 尚未开流，503 会在 Core 的请求钩子之内触发 HTTP 重试。
						w.Header().Set("Retry-After-Ms", "30")
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					delta["content"] = "```json\n{\"verdict\":\"pass\",\"summary\":\"late-verdict\",\"items\":[]}\n```"
					if action == "skip" {
						args, _ := json.Marshal(map[string]string{"command": "touch " + marker, "i": "检查"})
						delta = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": "late", "type": "function", "function": map[string]any{"name": "bash", "arguments": string(args)}}}}
						finish = "tool_calls"
					}
				} else if req.Model == "worker" && strings.Contains(string(req.Messages[len(req.Messages)-1].Content), "<composer-prediction>") {
					predicts.Store(true)
				}
				chunk(delta, nil, 0)
				chunk(map[string]any{}, finish, 20)
				io.WriteString(w, "data: [DONE]\n\n")
			}))
			defer model.Close()
			defer model.CloseClientConnections()
			e := &m16Env{stack: s}
			e.raw(t, "PUT", "/api/v1/agent-config/files/models.yml", `providers:
  fake:
    baseUrl: `+model.URL+`/v1
    apiKey: FAKE_MODEL_KEY
    api: openai-completions
    models:
      - {id: worker, reasoning: false, contextWindow: 1000000, maxTokens: 10000}
      - {id: checker, reasoning: false, contextWindow: 1000000, maxTokens: 10000, cost: {input: 10, output: 100, cacheRead: 1, cacheWrite: 10}}
`, 200)
			e.raw(t, "PUT", "/api/v1/agent-config/files/config.yml", "modelRoles:\n  default: fake/worker\ncomposer:\n  predictions: true\n", 200)
			var created struct{ Thread threadView }
			s.rest("POST", "/api/v1/threads", map[string]any{
				"prompt": "check me", "executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}, "thinkingLevel": "off",
				"review": map[string]any{"enabled": true, "thinkingLevel": "off", "model": map[string]string{"provider": "fake", "id": "checker"}},
			}, &created, 201)
			id := created.Thread.ID
			path := "/api/v1/threads/" + id + "/review"
			select {
			case <-started:
			case <-time.After(30 * time.Second):
				t.Fatal("没有开始检查")
			}
			want, cost := "passed", 0.012
			var stopped apigen.ThreadReview
			if action != "pass" {
				if action != "no-stream" {
					require.Eventually(t, func() bool {
						rows, err := s.srv.Store.Q.ListThreadChecks(t.Context(), id)
						if err != nil || len(rows) != 1 || rows[0].CheckThreadID == nil {
							return false
						}
						var streaming bool
						err = s.srv.Threads.Subscribe(t.Context(), *rows[0].CheckThreadID, func(snap threads.Snapshot) {
							for _, f := range snap.Agent.Live {
								if strings.Contains(string(f), "checking now") {
									streaming = true
								}
							}
						})
						return err == nil && streaming
					}, 5*time.Second, 20*time.Millisecond)
				}
				cmd := "stop"
				want = "stopped"
				if action == "skip" {
					cmd, want = "skip", "skipped"
				}
				s.rest("POST", path+"/action", map[string]string{"action": cmd}, &stopped, 200)
				require.Equal(t, want, string(stopped.State))
				if action == "no-stream" {
					cost = 0
					select {
					case <-disconnected:
					case <-time.After(300 * time.Millisecond):
						close(release)
					}
				} else if action != "partial" {
					// 停止已返回，模型稍后才报用量；不能把迟到的内容当成结论或执行工具。
					select {
					case <-disconnected:
						t.Fatal("还没拿到用量就断开了")
					case <-time.After(300 * time.Millisecond):
						close(release)
					}
				}
				if action == "partial" || action == "first" {
					cost = 0.0105
					select {
					case <-disconnected:
					case <-time.After(600 * time.Millisecond):
						t.Fatal("已有用量却还在等待生成")
					}
				}
			}
			require.Eventually(t, func() bool {
				rows, err := s.srv.Store.Q.ListThreadChecks(t.Context(), id)
				return err == nil && len(rows) == 1 && rows[0].FinishedAt != nil && rows[0].OrbID == nil
			}, 10*time.Second, 20*time.Millisecond)
			var detail apigen.ThreadReviewDetail
			s.rest("GET", path, nil, &detail, 200)
			require.NotNil(t, detail.Review)
			assert.Equal(t, want, string(detail.Review.State))
			step := detail.Steps[len(detail.Steps)-1]
			require.NotNil(t, step.Check)
			assert.InDelta(t, cost, step.CostUsd, 1e-9)
			assert.True(t, predicts.Load(), "普通线程仍应预测")
			assert.Equal(t, int32(1), checks.Load(), "检查环境只应发一次模型请求")
			assert.NoFileExists(t, marker)
			if action != "pass" {
				assert.Nil(t, step.Check.Verdict)
				assert.Greater(t, detail.Review.ChangedAt, stopped.ChangedAt, "通知已打开的审查面板重读花费")
				var late int
				require.NoError(t, s.srv.Store.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM entries WHERE thread_id = ? AND instr(payload, 'late-verdict') > 0`, *step.Check.CheckThreadID).Scan(&late))
				assert.Zero(t, late, "检查过程不能冒出迟到的结论")
			}
		})
	}
}
