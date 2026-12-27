package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

var busyRe = regexp.MustCompile(`(LONG|FAIL)-(\w+)`)

// 长工具还在跑时，线程要一直显示运行中，不管中间插进来什么；用钉住的真实 omp 走「模型报错 → 回退 → 重发 → 长工具」。没有 omp 时跳过（CI 没有）。

// busyLLM 对正文带 FAIL-<名字> 的消息回 400；带 LONG-<名字> 的先同时调用两个 bash，后一个等 dir 下出现 stop-<名字> 才结束。
type busyLLM struct {
	dir   string
	fails atomic.Int32 // 回过几次 400
}

func (l *busyLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
		Tools []json.RawMessage
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	kind, name, ran := "", "", false
	for _, m := range body.Messages {
		switch m.Role {
		case "user":
			if h := busyRe.FindSubmatch(m.Content); h != nil {
				kind, name, ran = string(h[1]), string(h[2]), false
			}
		case "tool":
			ran = true
		}
	}
	if kind == "FAIL" && len(body.Tools) > 0 {
		l.fails.Add(1)
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","message":"bad request"}}`)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(delta map[string]any, finish any) {
		b, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 0, "model": "m",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		w.(http.Flusher).Flush()
	}
	defer func() { _, _ = io.WriteString(w, "data: [DONE]\n\n") }()
	if kind == "LONG" && len(body.Tools) > 0 && !ran {
		var calls []any
		for i, c := range []string{"echo quick", "touch " + l.dir + "/start-" + name + "; while [ ! -f " + l.dir + "/stop-" + name + " ]; do sleep 0.05; done; echo ok"} {
			args, _ := json.Marshal(map[string]any{"command": c, "i": "x", "timeout": 600})
			calls = append(calls, map[string]any{"index": i, "id": fmt.Sprintf("call_%s_%d", name, i), "type": "function",
				"function": map[string]any{"name": "bash", "arguments": string(args)}})
		}
		chunk(map[string]any{"role": "assistant", "tool_calls": calls}, nil)
		chunk(map[string]any{}, "tool_calls")
		return
	}
	chunk(map[string]any{"role": "assistant", "content": "done"}, "stop")
}

type busyRig struct {
	*resendRig
	t   *testing.T // 当前子用例；重启时登记的清理仍归整个用例
	llm *busyLLM
	dir string
}

func newBusyRig(t *testing.T) *busyRig {
	llm := &busyLLM{dir: t.TempDir()}
	r := &busyRig{resendRig: newRealRig(t, llm), t: t, llm: llm, dir: llm.dir}
	r.create()
	r.idle(r.id)
	return r
}

// cmd 发一条命令并等它的应答。
func (r *busyRig) cmd(frame map[string]any) (out struct {
	Success bool
	Data    struct{ IsStreaming, IsSettled bool }
}) {
	r.t.Helper()
	b, _ := json.Marshal(frame)
	ch := make(chan json.RawMessage, 1)
	require.NoError(r.t, r.srv.Threads.Command(context.Background(), r.id, b, func(b json.RawMessage) { ch <- b }))
	select {
	case b := <-ch:
		require.NoError(r.t, json.Unmarshal(b, &out))
	case <-time.After(60 * time.Second):
		r.t.Fatal("等不到应答")
	}
	return out
}

func (r *busyRig) prompt(text string) bool {
	r.t.Helper()
	return r.cmd(map[string]any{"type": "prompt", "message": text, "streamingBehavior": "steer"}).Success
}

// refused 发一条 Core 会拒绝的消息。
func (r *busyRig) refused() {
	r.t.Helper()
	require.False(r.t, r.cmd(map[string]any{"type": "prompt", "message": "x", "streamingBehavior": "steer", "audios": []any{map[string]any{"bad": 1}}}).Success)
}

// long 让线程停在一个长工具里。
func (r *busyRig) long(name string) {
	r.t.Helper()
	require.True(r.t, r.prompt("LONG-"+name))
	r.started(name)
}

// started 等 name 的长工具跑起来。
func (r *busyRig) started(name string) {
	r.t.Helper()
	require.Eventually(r.t, func() bool { _, err := os.Stat(filepath.Join(r.dir, "start-"+name)); return err == nil }, 60*time.Second, 5*time.Millisecond)
}

func (r *busyRig) release(name string) {
	r.t.Helper()
	require.NoError(r.t, os.WriteFile(filepath.Join(r.dir, "stop-"+name), nil, 0o600))
}

// staysWorking 盯一阵状态：一次都不能离开运行中；之后 Core 也说还在跑，免得是工具已经结束了。
func (r *busyRig) staysWorking(d time.Duration) {
	r.t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		require.Equal(r.t, threads.StateWorking, r.threadRow(r.id).State)
	}
	require.True(r.t, r.cmd(map[string]any{"type": "get_state"}).Data.IsStreaming)
}

// coreRests 等 Core 自己说静止了。
func (r *busyRig) coreRests() {
	r.t.Helper()
	require.Eventually(r.t, func() bool { return r.cmd(map[string]any{"type": "get_state"}).Data.IsSettled }, 60*time.Second, 20*time.Millisecond)
}

// on 让后面的断言记在子用例 t 上。
func (r *busyRig) on(t *testing.T) {
	parent := r.t
	r.t = t
	t.Cleanup(func() { r.t = parent })
}

// entryOf 是正文含 text 的第一条会话条目。
func (r *busyRig) entryOf(text string) (id string) {
	r.t.Helper()
	require.Eventually(r.t, func() bool {
		es, err := r.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: r.id, Limit: 500})
		require.NoError(r.t, err)
		for _, e := range es {
			if e.Type == "message" && strings.Contains(string(e.Payload), text) {
				id = e.EntryID
				return true
			}
		}
		return false
	}, 20*time.Second, 10*time.Millisecond)
	return id
}

func TestE2EStaysWorkingRealOmp(t *testing.T) {
	r := newBusyRig(t)

	require.True(t, r.prompt("FAIL-a"))
	r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == threads.StateError })
	r.coreRests()
	require.True(t, r.cmd(map[string]any{"type": "retry"}).Success, "报错后重试，再报一次错")
	require.Eventually(t, func() bool { return r.llm.fails.Load() == 2 }, 60*time.Second, 5*time.Millisecond)
	r.coreRests()
	require.True(t, r.cmd(map[string]any{"type": "switch_leaf", "entryId": r.entryOf("FAIL-a")}).Success)

	for i, c := range []struct {
		name string
		do   func()
	}{
		{"回退后重发", func() {}},
		{"本地处理的斜杠命令", func() { require.True(r.t, r.prompt("/context")) }},
		{"被拒的消息", func() { r.refused() }},
		{"断线重连", func() { r.srv.Orbs.Kick(*r.threadRow(r.id).OrbID, "test") }},
		{"控制面重启", func() { r.restart() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r.on(t)
			name := fmt.Sprintf("n%d", i)
			r.long(name)
			defer r.release(name)
			c.do()
			r.staysWorking(3 * time.Second)
			r.release(name)
			r.idle(r.id)
		})
	}

	t.Run("已经停在空闲的，重启后恢复", func(t *testing.T) {
		r.on(t)
		r.long("stuck")
		require.NoError(t, r.srv.Store.Q.SetThreadState(context.Background(), db.SetThreadStateParams{State: threads.StateIdle, StateChangedAt: time.Now().UnixMilli(), ID: r.id}))
		r.restart()
		r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == threads.StateWorking })
		r.staysWorking(time.Second)
		r.release("stuck")
		r.idle(r.id)
	})

	t.Run("主人停止", func(t *testing.T) {
		r.on(t)
		r.long("abort")
		turn, err := r.srv.Threads.RunningTurn(context.Background(), r.id)
		require.NoError(t, err)
		require.NotNil(t, turn)
		require.True(t, r.cmd(map[string]any{"type": "abort", "orynTurn": turn.ID}).Success)
		r.idle(r.id)
	})
}

// 回合进行中插进本地命令或被拒的消息、控制面重启：完成通知与给协调者的回报都等真的做完，各一次。
func TestE2EDoneOnceRealOmp(t *testing.T) {
	prevDone := notifyDoneDelay
	notifyDoneDelay = 50 * time.Millisecond
	t.Cleanup(func() { notifyDoneDelay = prevDone })
	coretest.PinnedOmp(t, "../..")

	var mu sync.Mutex
	hooks := map[string][]string{} // 线程 → 收到的通知事件
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var e hookEvent
		_ = json.NewDecoder(r.Body).Decode(&e)
		mu.Lock()
		hooks[e.Thread.ID] = append(hooks[e.Thread.ID], e.Event)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hook.Close()

	s, _ := newM9Stack(t)
	llm := &busyLLM{dir: t.TempDir()}
	r := &busyRig{resendRig: newRealRigOn(t, s, llm), t: t, llm: llm, dir: llm.dir}
	var sp apigen.Space
	s.rest("POST", "/api/v1/spaces", map[string]any{"name": "S", "goal": "x"}, &sp, 201)
	var created struct {
		Thread threadView `json:"thread"`
	}
	s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "hi", "spaceId": sp.ID, "executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &created, 201)
	r.id = created.Thread.ID
	r.idle(r.id)
	s.idle(sp.ThreadID)
	s.rest("POST", "/api/v1/notification-channels", map[string]any{"kind": "webhook", "name": "e2e", "webhook": map[string]any{"url": hook.URL, "secret": "s"}}, nil, 201)

	notified := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(hooks[r.id])
	}
	reports := func() (n int) {
		es, err := r.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: sp.ThreadID, Limit: 500})
		require.NoError(t, err)
		for _, e := range es {
			var m struct{ Message struct{ Role string } }
			// 假的协调 agent 会在回答里复述原文，只数它收到的
			if e.Type == "message" && json.Unmarshal(e.Payload, &m) == nil && m.Message.Role == "user" && strings.Contains(string(e.Payload), "[Oryn thread report · automatic] "+r.id) {
				n++
			}
		}
		return n
	}
	for i, c := range []struct {
		name string
		do   func()
	}{
		{"没有插曲", func() {}},
		{"本地处理的斜杠命令", func() { require.True(r.t, r.prompt("/context")) }},
		{"被拒的消息", func() { r.refused() }},
		{"断线重连", func() { r.srv.Orbs.Kick(*r.threadRow(r.id).OrbID, "test") }},
		{"控制面重启", func() { r.restart() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r.on(t)
			name := fmt.Sprintf("d%d", i)
			notes, reps := len(notified()), reports()
			args, _ := json.Marshal(map[string]any{"threadId": r.id, "message": "LONG-" + name})
			res := r.srv.Coord.HostToolCall(context.Background(), threads.HostToolCall{ThreadID: sp.ThreadID, Kind: threads.KindSpace, SpaceID: sp.ID, Name: "send_message", Args: args})
			require.False(t, res.IsError, res.Text)
			r.started(name)
			defer r.release(name)
			c.do()
			time.Sleep(2 * time.Second)
			assert.Len(t, notified(), notes, "没做完就通知了")
			assert.Equal(t, reps, reports(), "没做完就回报了")
			r.release(name)
			assert.Eventually(t, func() bool { return len(notified()) == notes+1 && reports() == reps+1 }, 30*time.Second, 20*time.Millisecond, "做完之后各来一次")
			time.Sleep(2 * time.Second)
			assert.Equal(t, []string{"thread.done"}, notified()[notes:], "只通知一次")
			assert.Equal(t, reps+1, reports(), "只回报一次")
		})
	}
}
