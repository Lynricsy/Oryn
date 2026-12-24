package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// 一次保存里撤掉 a、写错 b、保留 c，模型请求经真实的出站代理：c 的新线程照常，撤掉的一次也收不到，写错的只影响自己并说明原因；
// 改正之后不重启就恢复。控制面自己的 omp 没配、卡死、起不来，或刚保存完就重启，结果都一样；orb 里的 models.yml 改过又
// 留不下底时也一样：旧文件挪开，撤掉的服务不会复活。
func TestE2EModelConfigRealOmp(t *testing.T) {
	omp := coretest.SharedNatives(t, coretest.PinnedOmp(t, "../.."))
	for _, how := range []string{"没配 omp_path", "omp_path 卡死", "omp_path 起不来", "保存后立刻重启", "改过的配置存不下来"} {
		t.Run(how, func(t *testing.T) {
			var mu sync.Mutex
			hits := map[string]int{}
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				mu.Lock()
				key := strings.Split(r.URL.Path, "/")[1]
				hits[key]++ // 含 omp 探测服务用的 GET：撤掉的连这些也不该收到
				if r.Method == "POST" {
					hits["模型请求 "+key]++
				}
				mu.Unlock()
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, `data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":null}]}`+"\n\n"+
					`data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`+"\n\ndata: [DONE]\n\n")
			}))
			t.Cleanup(func() { up.CloseClientConnections(); up.Close() })
			took := func() map[string]int {
				mu.Lock()
				defer mu.Unlock()
				out := hits
				hits = map[string]int{}
				return out
			}

			var s *stack
			script := map[string]string{"omp_path 卡死": "exec sleep 3600", "omp_path 起不来": "exit 1"}[how]
			if script == "" {
				s = newStack(t, m9Idle)
			} else {
				bad := filepath.Join(t.TempDir(), "omp")
				require.NoError(t, os.WriteFile(bad, []byte("#!/bin/sh\n"+script+"\n"), 0o755))
				s, _ = newM9Stack(t, func(c *config.Orynd) { c.Coordinator.OmpPath = bad })
			}
			t.Setenv("ORYN_AGENT_BIN", egressPortOmp(t, omp))

			e := &m16Env{stack: s}
			prov := func(key, api string) string {
				return fmt.Sprintf("  %s:\n    baseUrl: %s/%s/v1\n    apiKey: k-%s\n    api: %s\n    models: [{id: m, contextWindow: 200000, maxTokens: 1000}]\n", key, up.URL, key, key, api)
			}
			const api = "openai-completions"
			save := func(provs ...string) {
				start := time.Now()
				e.raw(t, "PUT", "/api/v1/agent-config/files/models.yml", "providers:\n"+strings.Join(provs, ""), 200)
				assert.Less(t, time.Since(start), 5*time.Second, "保存不等 omp")
			}
			create := func(key string) string {
				var out struct {
					Thread threadView `json:"thread"`
				}
				s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "hi", "model": map[string]any{"provider": key, "id": "m"},
					"executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &out, 201)
				return out.Thread.ID
			}
			settles := func(id, want string) {
				t.Helper()
				require.Eventually(t, func() bool {
					var out threadView
					s.rest("GET", "/api/v1/threads/"+id, nil, &out, 200)
					return out.State == want
				}, 60*time.Second, 50*time.Millisecond, "等 %s", want)
			}

			save(prov("a", api), prov("b", api), prov("c", api))
			old := create("a")
			settles(old, "idle")
			require.NotZero(t, took()["模型请求 a"])

			if how == "改过的配置存不下来" {
				storetest.Break(t, s.srv.Store, "config_copies") // 各 orb 的 models.yml 都被上面的脚本改过
			}
			save(prov("b", "openai-complet"), prov("c", api))
			if how == "保存后立刻重启" {
				s.restart()
			}
			settles(create("c"), "idle")
			assert.NotZero(t, took()["模型请求 c"], "正常的服务照常开新线程")
			b := create("b")
			settles(b, "error")
			s.rest("POST", "/api/v1/threads/"+old+"/messages", map[string]any{"key": "again-0001", "message": "再来"}, nil, 202)
			settles(old, "error")
			got := took()
			assert.Zero(t, got["a"], "撤掉的服务一次也收不到")
			assert.Zero(t, got["b"], "写错的服务一次也收不到")
			if how == "改过的配置存不下来" {
				var v threadView
				s.rest("GET", "/api/v1/threads/"+old, nil, &v, 200)
				home := filepath.Join(s.drv.Root, "orbs", v.OrbID, "home")
				now, err := os.ReadFile(filepath.Join(home, ".omp", "agent", "models.yml"))
				require.NoError(t, err)
				assert.NotContains(t, string(now), "/llm/a/")
				held, _ := filepath.Glob(filepath.Join(home, ".oryn", "config-held", "*", "models.yml"))
				require.NotEmpty(t, held, "改过的原文还在")
				b, err := os.ReadFile(held[0])
				require.NoError(t, err)
				assert.Contains(t, string(b), "/llm/a/")
			}
			var page struct {
				Entries []struct {
					Payload struct {
						Message struct {
							ErrorMessage string `json:"errorMessage"`
						} `json:"message"`
					} `json:"payload"`
				} `json:"entries"`
			}
			s.rest("GET", "/api/v1/threads/"+b+"/entries?limit=100", nil, &page, 200)
			var why []string
			for _, x := range page.Entries {
				if m := x.Payload.Message.ErrorMessage; m != "" {
					why = append(why, m)
				}
			}
			require.Len(t, why, 1, "只试一次")
			assert.Contains(t, why[0], "api 只能是")

			save(prov("b", api), prov("c", api))
			settles(create("b"), "idle")
			assert.NotZero(t, took()["模型请求 b"], "改正之后不重启就恢复")
		})
	}
}

// egressPortOmp 返回一个先改端口再运行 omp 的脚本：测试里各 orb 的出站代理端口是随机的，从 orbd（父进程）监听的端口里认出它，
// 换掉下发配置里固定的那个。agent 进程拿到的环境变量记在 $HOME/agent-env。
func egressPortOmp(t *testing.T, omp string) string {
	t.Helper()
	wrap := filepath.Join(t.TempDir(), "omp")
	require.NoError(t, os.WriteFile(wrap, []byte(`#!/bin/sh
env > "$HOME/agent-env"
f="$HOME/.omp/agent/models.yml"
for p in $(ss -ltnpH | grep "pid=$PPID," | awk '{print $4}' | sed 's/.*://'); do
	curl -s -m 2 "http://127.0.0.1:$p/llm/none/v1/models" | grep -q model_provider_missing && port=$p && break
done
fix() { [ -f "$f" ] && grep -q 127.0.0.1:7811 "$f" && sed -i "s#127.0.0.1:7811#127.0.0.1:$port#" "$f"; }
fix
(while kill -0 $$ 2>/dev/null; do fix; sleep 0.05; done) >/dev/null 2>&1 &
exec '`+omp+`' "$@"
`), 0o755))
	return wrap
}
