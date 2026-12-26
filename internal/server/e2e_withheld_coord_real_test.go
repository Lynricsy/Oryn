package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
)

func (s *stack) uploadLibraryAs(threadID, name string, data []byte) string {
	s.t.Helper()
	resp := s.orbReq("POST", "/api/v1/assistant/files?"+url.Values{"name": {name}, "threadId": {threadID}}.Encode(), bytes.NewReader(data), map[string]string{"Content-Type": "application/octet-stream"})
	b := readAll(s.t, resp)
	require.Equal(s.t, http.StatusCreated, resp.StatusCode, "%s", b)
	var f struct {
		ID string `json:"id"`
	}
	require.NoError(s.t, json.Unmarshal(b, &f))
	return f.ID
}

// 全局助手与 Space 对话：插话排着等模型读时打码，之后控制面重启或不重启。跑在协调宿主里的真实 omp，按模型实际收到的像素判定。
// 没有钉住的 omp 时跳过（CI 没有）。
func TestE2EWithheldCoordinatorRealOmp(t *testing.T) {
	omp := coretest.PinnedOmp(t, "../..")
	for _, kind := range []string{"助手", "Space"} {
		for _, sourced := range []bool{true, false} {
			for _, restart := range []bool{false, true} {
				name := kind + map[bool]string{true: "/带来源", false: "/不带来源"}[sourced] + map[bool]string{true: "/打码后重启", false: "/排队时打码"}[restart]
				t.Run(name, func(t *testing.T) {
					r := newCoordRig(t, omp, kind)
					s := r.stack
					var images []any
					for _, n := range []string{"red", "green"} {
						r.att[n] = s.uploadLibraryAs(r.id, n+".png", swatch(n))
						img := map[string]any{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(swatch(n))}
						if sourced {
							img["orynRef"] = r.att[n]
						}
						images = append(images, img)
					}
					got := r.cmd(map[string]any{"type": "steer", "message": "look.", "images": images, "orynFiles": []string{r.att["red"], r.att["green"]}})
					require.Equal(t, true, got["success"], "%v", got)
					s.withhold(r.id, []string{r.att["red"]}, []string{"m1"})
					if restart {
						r.restart()
					}
					if !restart { // 撤回是异步的：放行之前先等它做完，否则模型可能抢先读走
						require.Eventually(t, func() bool {
							b, _ := json.Marshal(r.cmd(map[string]any{"type": "get_queue"}))
							return !strings.Contains(string(b), r.att["red"]) && strings.Contains(string(b), r.att["green"])
						}, 20*time.Second, 20*time.Millisecond, "没有撤回")
					}
					got = r.cmd(map[string]any{"type": "steer", "message": "THE-END"})
					require.Equal(t, true, got["success"], "%v", got)
					close(r.llm.gate("main"))
					var seen []steerSeen
					read := func() bool { // 去图补发的那条可能排在 THE-END 后面
						r.llm.mu.Lock()
						defer r.llm.mu.Unlock()
						var got []steerSeen
						ended := false
						for _, m := range r.llm.last["main"] {
							ended = ended || strings.Contains(m.text, "THE-END")
							if strings.Contains(m.text, "look.") {
								got = append(got, m)
							}
						}
						if ended { // 之后标题、预测之类的旁路请求可能不带这些消息，不能让它们盖掉
							seen = got
						}
						return ended && (restart || len(seen) > 0)
					}
					require.Eventually(t, read, 60*time.Second, 20*time.Millisecond)
					time.Sleep(time.Second)
					read()
					r.llm.mu.Lock()
					side := colours(r.llm.side["main"])
					r.llm.mu.Unlock()
					assert.NotContains(t, side, "red", "旁路请求也不能带出原图")
					if restart { // 协调宿主随控制面退出，它的 agent 里排着的消息不保留（没打码的也一样）：只看原图没有送达
						assert.NotContains(t, colours(seen), "red")
						return
					}
					require.Len(t, seen, 1, "%v", seen)
					want := []string{"green"}
					if !sourced { // 分不清哪张是哪张：内联图都去掉，无关的文件仍列在附件块里
						want = []string{}
					}
					assert.Equal(t, want, colours(seen))
					assert.Contains(t, seen[0].text, "[Oryn: ")
					assert.Contains(t, seen[0].text, r.att["green"])
					assert.NotContains(t, seen[0].text, r.att["red"])
				})
			}
		}
	}
}

// newCoordRig 起协调宿主里的真实 omp，建一个助手或 Space 对话，停在第一次模型请求里。
func newCoordRig(t *testing.T, omp, kind string) *steerRig {
	t.Helper()
	s, _ := newM9Stack(t, func(c *config.Orynd) { c.Coordinator.OmpPath = omp })
	r := &steerRig{stack: s, llm: &steerLLM{gates: map[string]chan struct{}{}, last: map[string][]steerSeen{}, side: map[string][]steerSeen{}, n: map[string]int{}}, att: map[string]string{}}
	srv := httptest.NewServer(r.llm)
	t.Cleanup(func() { srv.CloseClientConnections(); srv.Close() })
	e := &m16Env{stack: s}
	e.raw(t, "PUT", "/api/v1/agent-config/files/models.yml", "providers:\n  fake:\n    baseUrl: "+srv.URL+
		"/v1\n    apiKey: k\n    api: openai-completions\n    models:\n      - {id: fake-model, name: Fake, input: [text, image], contextWindow: 1000000, maxTokens: 1000}\n", 200)
	// 同一个对话要跑上百遍：压缩掉开头的 ASSIGN-main，假模型就认不出它是谁
	e.raw(t, "PUT", "/api/v1/agent-config/files/config.yml", "modelRoles:\n  default: fake/fake-model\n  task: fake/fake-model\n"+
		"compaction:\n  enabled: false\n", 200)
	if kind == "助手" {
		var env apigen.ThreadEnvelope
		s.rest("POST", "/api/v1/assistant/conversations", nil, &env, 201)
		r.id = env.Thread.ID
	} else if kind == "主线" {
		var main struct{ Thread threadView }
		s.rest("GET", "/api/v1/assistant/main", nil, &main, 200)
		r.id = main.Thread.ID
	} else {
		var sp apigen.Space
		s.rest("POST", "/api/v1/spaces", map[string]any{"name": "Probe", "goal": "x"}, &sp, 201)
		r.id = sp.ThreadID
	}
	got := r.cmd(map[string]any{"type": "prompt", "message": "ASSIGN-main"})
	require.Equal(t, true, got["success"], "%v", got)
	require.Eventually(t, func() bool { return r.llm.started("main") }, 90*time.Second, 10*time.Millisecond, "模型没有收到第一条")
	return r
}
