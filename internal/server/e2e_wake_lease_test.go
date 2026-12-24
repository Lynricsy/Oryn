package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 唤醒 orb 的任务刚被认领、应答还没到 provider，控制面就重启了：provider 重连后立刻拿回同一次认领；不带认领标识的旧版执行端要等
// 认领租约到期才有人重做。其间消息一直排着、页面看得到，也取得回；之后自动唤醒，只送一次，并按那时的情况处理。
func TestE2EWakeClaimedThenRestart(t *testing.T) {
	const lease = 4 * time.Second
	const old = "旧版执行端"
	for _, during := range []string{"什么都不做", "取回", "打码", "停掉环境", old + "/什么都不做", old + "/取回", old + "/打码", old + "/停掉环境"} {
		t.Run(during, func(t *testing.T) {
			during, leased := strings.CutPrefix(during, old+"/")
			s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
			var created struct {
				Thread threadView `json:"thread"`
			}
			s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "hello", "executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &created, 201)
			id := created.Thread.ID
			orb := s.idle(id).OrbID
			red, green := s.upload("red.png", id, swatch("red")), s.upload("green.png", id, swatch("green"))
			s.rest("POST", "/api/v1/orbs/"+orb+"/pause", map[string]string{"mode": "stop"}, nil, 202)
			s.waitOrbState(orb, "stopped", 60*time.Second)

			// 换上会扣住唤醒任务认领应答的控制面
			claimed := make(chan struct{}, 1)
			s.http.CloseClientConnections()
			s.http.Close()
			s.srv.Close()
			srv, err := New(context.Background(), s.cfg)
			require.NoError(t, err)
			if leased {
				srv.Jobs.ClaimLease = lease
			}
			s.srv = srv
			s.http = serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/provider/v1/jobs/claim" {
					srv.Handler.ServeHTTP(w, r)
					return
				}
				if leased {
					withoutClaimKey(t, r)
				}
				rec := httptest.NewRecorder()
				srv.Handler.ServeHTTP(rec, r)
				if bytes.Contains(rec.Body.Bytes(), []byte(`"spawn"`)) {
					claimed <- struct{}{}
					<-r.Context().Done()
					return
				}
				for k, v := range rec.Header() {
					w.Header()[k] = v
				}
				w.WriteHeader(rec.Code)
				_, _ = w.Write(rec.Body.Bytes())
			}), s.http.Listener.Addr().String())

			s.rest("POST", "/api/v1/threads/"+id+"/messages", map[string]any{"key": "wake-key-1", "message": "看这两张", "attachments": []string{red.ID, green.ID}}, nil, 202)
			select {
			case <-claimed:
			case <-time.After(30 * time.Second):
				t.Fatal("唤醒任务没有被认领")
			}
			// 重启后先扣住新的认领，到下面几步做完
			s.http.CloseClientConnections()
			s.http.Close()
			s.srv.Close()
			release := make(chan struct{})
			next, err := New(context.Background(), s.cfg)
			require.NoError(t, err)
			s.srv = next
			s.http = serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/provider/v1/jobs/claim" {
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				next.Handler.ServeHTTP(w, r)
			}), s.http.Listener.Addr().String())
			t.Cleanup(func() { s.http.Close(); next.Close() })

			keys := s.waitingKeys(id)
			require.Len(t, keys, 1, "重启后页面仍列出这条消息")
			require.Empty(t, s.userTexts(id)[1:], "没有显示成已经送达")
			switch during {
			case "取回":
				got, err := s.srv.Threads.ReturnWaiting(context.Background(), id, keys)
				require.NoError(t, err)
				require.Equal(t, []apigen.WaitingResult{{Key: keys[0], Status: "returned"}}, got)
			case "打码":
				s.withhold(id, []string{red.ID}, []string{"m1"})
			case "停掉环境":
				s.restErr("POST", "/api/v1/orbs/"+orb+"/pause", map[string]string{"mode": "stop"}, 409) // 唤醒途中停不了，消息不受影响
			}
			row, err := s.srv.Store.Q.LatestOrbJob(context.Background(), db.LatestOrbJobParams{OrbID: &orb, Op: jobs.OpSpawn})
			require.NoError(t, err)
			require.Equal(t, "claimed", row.State)
			close(release)

			// 到期后由每 15 秒一次的巡检重排；除了「什么都不做」，别的不等那一轮
			expire := func() {
				time.Sleep(lease)
				require.NoError(t, s.srv.Jobs.Sweep(context.Background()))
			}
			texts := func() (out []string) {
				for _, x := range s.userTexts(id) {
					if strings.Contains(x, "看这两张") {
						out = append(out, x)
					}
				}
				return out
			}
			if leased && during != "什么都不做" {
				expire()
			}
			s.waitOrbState(orb, "ready", 60*time.Second)
			if during == "取回" {
				require.Never(t, func() bool { return len(texts()) > 0 }, 5*time.Second, 200*time.Millisecond, "取回的不再执行")
				d, err := s.srv.Threads.GetComposerDraft(context.Background(), id)
				require.NoError(t, err)
				require.Len(t, d.Conflicts, 1)
				assert.Contains(t, d.Conflicts[0].Text, "看这两张")
				return
			}
			require.Eventually(t, func() bool { return len(texts()) > 0 }, 60*time.Second, 50*time.Millisecond, "认领回来或租约到期后送达")
			s.waitThread(id, 60*time.Second, func(v threadView) bool { return v.State == "idle" || v.State == "awaiting_input" }) // 假 agent 见到附件块里的 task 会停下提问
			got := texts()
			require.Len(t, got, 1, "只送一次")
			assert.Equal(t, during != "打码", strings.Contains(got[0], red.ID))
			assert.Contains(t, got[0], green.ID)
			assert.Empty(t, s.waitingKeys(id))
		})
	}
}

// withoutClaimKey 去掉认领请求里的标识，如同旧版执行端。
func withoutClaimKey(t *testing.T, r *http.Request) {
	t.Helper()
	var m map[string]any
	if err := json.NewDecoder(r.Body).Decode(&m); !assert.NoError(t, err) {
		return
	}
	delete(m, "claimKey")
	b, _ := json.Marshal(m)
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(b)), int64(len(b))
}

// waitingKeys 是刚打开这个线程的页面看到的、还没送出的消息。
func (s *stack) waitingKeys(id string) (keys []string) {
	s.t.Helper()
	ws := s.dialRaw()
	ws.send(map[string]any{"type": "sub", "threadId": id})
	deadline := time.After(10 * time.Second)
	for {
		select {
		case b, ok := <-ws.ch:
			require.True(s.t, ok, "WS 连接被关闭")
			var m struct {
				Type  string `json:"type"`
				Agent struct {
					Waiting []apigen.WaitingMessage `json:"waiting"`
				} `json:"agent"`
			}
			if json.Unmarshal(b, &m) != nil || m.Type != "thread.snapshot" {
				continue
			}
			for _, w := range m.Agent.Waiting {
				keys = append(keys, w.Key)
			}
			return keys
		case <-deadline:
			s.t.Fatal("没有收到线程快照")
		}
	}
}
