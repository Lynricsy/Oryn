package realtime_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/realtime"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

var fakeompBin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "oryn-realtime-*")
	if err != nil {
		panic(err)
	}
	fakeompBin, err = threadstest.BuildFakeOmp(dir)
	if err != nil {
		panic(err)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type tickets struct{}

func (tickets) Redeem(t string) (auth.Principal, bool) {
	if t == "bad" {
		return auth.Principal{}, false
	}
	return auth.Principal{Kind: "device", ID: t}, true
}

type revocations struct{ fn func(kind, id string) }

func (r *revocations) Subscribe(fn func(kind, id string)) { r.fn = fn }

type env struct {
	t    *testing.T
	st   *store.Store
	orbs *threadstest.Orbs
	svc  *threads.Service
	hub  *realtime.Hub
	srv  *httptest.Server
	rev  *revocations
}

// newEnv 组装线程服务 + hub + 扮演 orbd 的测试替身；agentEnv 追加到 fakeomp 的环境（如 FAKEOMP_LEGACY_CORE=1）。
func newEnv(t *testing.T, agentEnv ...string) *env {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(context.Background(), dir+"/data")
	require.NoError(t, err)
	orbs, err := threadstest.NewOrbs(st, fakeompBin, dir+"/orbs", append([]string{"FAKEOMP_DELAY_MS=40"}, agentEnv...)...)
	require.NoError(t, err)
	svc := threads.New(threads.Config{DataDir: dir + "/data", WakeOnFocus: true}, st, orbs)
	rev := &revocations{}
	hub := realtime.New(svc, tickets{}, rev, nil)
	srv := httptest.NewServer(hub)
	t.Cleanup(func() {
		srv.Close()
		orbs.Close()
		svc.Close()
		_ = st.Close()
	})
	return &env{t: t, st: st, orbs: orbs, svc: svc, hub: hub, srv: srv, rev: rev}
}

type msg struct {
	Type        string          `json:"type"`
	ThreadID    string          `json:"threadId"`
	ID          string          `json:"id"`
	Code        string          `json:"code"`
	RequestID   string          `json:"requestId"`
	Frame       json.RawMessage `json:"frame"`
	Response    json.RawMessage `json:"response"`
	Entries     []threads.Entry `json:"entries"`
	LeafEntryID *string         `json:"leafEntryId"`
	LastSeq     int64           `json:"lastSeq"`
	// term.resized
	TerminalID string `json:"terminalId"`
	Cols       int    `json:"cols"`
	Rows       int    `json:"rows"`
	// thread.snapshot / transcript.reset
	TranscriptRev int64           `json:"transcriptRev"`
	FullReplay    bool            `json:"fullReplay"`
	WindowStart   int64           `json:"windowStart"`
	WindowTrail   []threads.Entry `json:"windowTrail"`
	Upsert        []struct {
		ID    string `json:"id"`
		State string `json:"state"`
	} `json:"upsert"`
	Agent struct {
		Status    string            `json:"status"`
		Live      []json.RawMessage `json:"live"`
		PendingUI []json.RawMessage `json:"pendingUi"`
	} `json:"agent"`
	raw []byte
}

func (m msg) frameType() string {
	var f struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(m.Frame, &f)
	return f.Type
}

type client struct {
	t  *testing.T
	ws *websocket.Conn
	ch chan msg
}

func (e *env) dial(ticket string) *client {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/?ticket=" + ticket
	ws, _, err := websocket.Dial(ctx, url, nil)
	require.NoError(e.t, err)
	ws.SetReadLimit(64 << 20)
	c := &client{t: e.t, ws: ws, ch: make(chan msg, 10000)}
	go func() {
		defer close(c.ch)
		for {
			_, b, err := ws.Read(context.Background())
			if err != nil {
				return
			}
			var m msg
			require.NoError(e.t, json.Unmarshal(b, &m))
			m.raw = b
			c.ch <- m
		}
	}()
	e.t.Cleanup(func() { _ = ws.CloseNow() })
	first := c.next(func(m msg) bool { return true })
	require.Equal(e.t, "index", first.Type)
	return c
}

func (c *client) send(v any) {
	c.t.Helper()
	b, _ := json.Marshal(v)
	require.NoError(c.t, c.ws.Write(context.Background(), websocket.MessageText, b))
}

// next 返回第一条满足 pred 的消息（其余消息被丢弃）。
func (c *client) next(pred func(msg) bool) msg {
	c.t.Helper()
	timeout := time.After(20 * time.Second)
	for {
		select {
		case m, ok := <-c.ch:
			if !ok {
				c.t.Fatal("websocket closed")
			}
			if pred(m) {
				return m
			}
		case <-timeout:
			c.t.Fatal("timed out waiting for message")
		}
	}
}

// collect 收集消息直到 stop 返回真（含该条）。
func (c *client) collect(stop func(msg) bool) []msg {
	c.t.Helper()
	var out []msg
	c.next(func(m msg) bool {
		out = append(out, m)
		return stop(m)
	})
	return out
}

func isFrame(typ string) func(msg) bool {
	return func(m msg) bool { return m.Type == "frame" && m.frameType() == typ }
}

func (e *env) waitState(id, want string) {
	e.t.Helper()
	require.Eventually(e.t, func() bool {
		th, err := e.svc.Get(context.Background(), id)
		return err == nil && string(th.State) == want
	}, 20*time.Second, 20*time.Millisecond, "thread %s never reached %s", id, want)
}

// waitMessages 等线程至少 n 条消息条目落库且最后一条是 assistant。线程状态由实时帧驱动，条目由 orbd 的 tailer
// 另行复制，二者没有先后保证：转入 idle 时回合的最后一条 assistant 消息可能尚未入库。
func (e *env) waitMessages(id string, n int) {
	e.t.Helper()
	require.Eventually(e.t, func() bool {
		page, err := e.svc.Entries(context.Background(), id, 0, 500)
		require.NoError(e.t, err)
		roles := entryRoles(e.t, page.Entries)
		return len(roles) >= n && roles[len(roles)-1] == "assistant"
	}, 20*time.Second, 20*time.Millisecond, "thread %s never stored %d messages", id, n)
}

func entryRoles(t *testing.T, es []threads.Entry) []string {
	var roles []string
	for _, e := range es {
		if e.Type != "message" {
			continue
		}
		var p struct {
			Message struct {
				Role string `json:"role"`
			} `json:"message"`
		}
		require.NoError(t, json.Unmarshal(e.Payload, &p))
		roles = append(roles, p.Message.Role)
	}
	return roles
}

func TestThreadEndToEnd(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	a := e.dial("dev_a")

	th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hello there"})
	require.NoError(t, err)
	assert.Equal(t, threads.StateProvisioning, string(th.State))
	require.NotNil(t, th.OrbID)
	a.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": 0})

	// A：快照 → 帧流，记录 index.patch 中的状态序列
	var states []string
	var frames []string
	var b *client
	var bSnap msg
	a.next(func(m msg) bool {
		switch m.Type {
		case "index.patch":
			for _, u := range m.Upsert {
				if u.ID == th.ID && (len(states) == 0 || states[len(states)-1] != u.State) {
					states = append(states, u.State)
				}
			}
		case "frame":
			frames = append(frames, m.frameType())
			// 流式中途加入第二个订阅者
			if m.frameType() == "message_update" && b == nil {
				b = e.dial("dev_b")
				b.send(map[string]any{"type": "sub", "threadId": th.ID})
				bSnap = b.next(func(m msg) bool { return m.Type == "thread.snapshot" })
			}
		}
		return len(states) > 0 && states[len(states)-1] == threads.StateIdle
	})
	assert.Equal(t, []string{threads.StateProvisioning, threads.StateWorking, threads.StateIdle}, states)
	assert.Equal(t, []string{"message_start", "message_update", "message_end", "tool_execution_start", "tool_execution_end", "agent_end"},
		subsequence(frames, "message_start", "message_update", "message_end", "tool_execution_start", "tool_execution_end", "agent_end"))

	require.NotNil(t, b, "second subscriber joined mid-stream")
	require.NotEmpty(t, bSnap.Agent.Live, "late subscriber gets in-flight frames")
	var first struct {
		Type string `json:"type"`
	}
	require.NoError(t, json.Unmarshal(bSnap.Agent.Live[0], &first))
	assert.Equal(t, "message_start", first.Type)

	e.waitState(th.ID, threads.StateIdle)
	require.Eventually(t, func() bool {
		page, err := e.svc.Entries(ctx, th.ID, 0, 500)
		require.NoError(t, err)
		roles := entryRoles(t, page.Entries)
		return len(roles) >= 4 && roles[0] == "user" && roles[len(roles)-1] == "assistant"
	}, 10*time.Second, 20*time.Millisecond)
	// 整回合结束、条目入库后叠加层清干净（fakeomp 的提交帧逐条接替在途消息）
	late := e.dial("dev_c")
	late.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": 0})
	lateSnap := late.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.Empty(t, lateSnap.Agent.Live, "回合结束后没有在途帧")
	_ = late.ws.CloseNow()
	got, err := e.svc.Get(ctx, th.ID)
	require.NoError(t, err)
	assert.True(t, got.Unread, "转入 idle 时无连接 focus → 未读")
	a.send(map[string]any{"type": "focus", "threadId": th.ID})
	require.Eventually(t, func() bool { g, _ := e.svc.Get(ctx, th.ID); return !g.Unread }, 5*time.Second, 10*time.Millisecond)

	// 派生记录
	var usage, tools int
	require.NoError(t, e.st.DB.QueryRow(`SELECT COUNT(*) FROM usage_records WHERE thread_id = ?`, th.ID).Scan(&usage))
	require.NoError(t, e.st.DB.QueryRow(`SELECT COUNT(*) FROM tool_calls WHERE thread_id = ?`, th.ID).Scan(&tools))
	assert.Equal(t, 2, usage)
	assert.Equal(t, 1, tools)

	// 托管命令被拒
	a.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": "x1", "frame": map[string]any{"type": "open_session"}})
	assert.Equal(t, "managed_by_oryn", a.next(func(m msg) bool { return m.Type == "error" && m.ID == "x1" }).Code)

	// ask：两个客户端都看到请求，先答者生效，另一端收到 ui.resolved
	a.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": "c1", "frame": map[string]any{"type": "prompt", "message": "please ask me"}})
	res := a.next(func(m msg) bool { return m.Type == "res" && m.ID == "c1" })
	var resp struct {
		ID      string `json:"id"`
		Success bool   `json:"success"`
	}
	require.NoError(t, json.Unmarshal(res.Response, &resp))
	assert.True(t, resp.Success)
	assert.Equal(t, "c1", resp.ID, "应答 id 换回客户端 id")
	reqA := a.next(isFrame("extension_ui_request"))
	reqB := b.next(isFrame("extension_ui_request"))
	var ui struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(reqA.Frame, &ui))
	assert.JSONEq(t, string(reqA.Frame), string(reqB.Frame))
	e.waitState(th.ID, threads.StateAwaitingInput)

	// 带 id 的作答有回执；没等到时用同一个 key 重发照样算收下，别的连接后答的被拒
	answer := map[string]any{"type": "ui.response", "threadId": th.ID, "id": "a1", "key": "answer-key-1", "frame": map[string]any{"type": "extension_ui_response", "id": ui.ID, "value": "beta"}}
	accepted := func(m msg) bool {
		return m.Type == "res" && m.ID == "a1" && strings.Contains(string(m.Response), `"success":true`)
	}
	a.send(answer)
	assert.Equal(t, ui.ID, a.next(func(m msg) bool { return m.Type == "ui.resolved" }).RequestID)
	assert.Equal(t, ui.ID, b.next(func(m msg) bool { return m.Type == "ui.resolved" }).RequestID)
	a.next(accepted)
	a.send(answer)
	a.next(accepted)
	b.send(map[string]any{"type": "ui.response", "threadId": th.ID, "id": "b1", "frame": map[string]any{"type": "extension_ui_response", "id": ui.ID, "value": "gamma"}})
	refused := b.next(func(m msg) bool { return m.Type == "error" })
	assert.Equal(t, "ui_resolved", refused.Code)
	assert.Equal(t, "b1", refused.ID)

	// 等回合结束且条目里出现所选值
	var lastSeq int64
	a.next(func(m msg) bool {
		if m.Type == "entries" {
			lastSeq = m.LastSeq
			for _, en := range m.Entries {
				if strings.Contains(string(en.Payload), "You picked beta") && strings.Contains(string(en.Payload), `"stopReason":"toolUse"`) {
					return true
				}
			}
		}
		return false
	})
	a.next(isFrame("session_settled"))
	e.waitState(th.ID, threads.StateIdle)
	e.waitMessages(th.ID, 8) // 两个回合各 4 条消息：等最后几行入库
	page, err := e.svc.Entries(ctx, th.ID, 0, 500)
	require.NoError(t, err)
	lastSeq = page.LastSeq

	// 重连：afterSeq 之后无重复
	c := e.dial("dev_c")
	c.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": lastSeq - 2})
	snap := c.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.Equal(t, lastSeq, snap.LastSeq)
	ent := c.next(func(m msg) bool { return m.Type == "entries" })
	require.Len(t, ent.Entries, 2)
	assert.Equal(t, lastSeq-1, ent.Entries[0].Seq)
	assert.Equal(t, lastSeq, ent.Entries[1].Seq)

	d := e.dial("dev_d")
	d.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": 0})
	seen := map[int64]bool{}
	d.next(func(m msg) bool {
		if m.Type == "entries" {
			for _, en := range m.Entries {
				assert.False(t, seen[en.Seq], "duplicate seq %d", en.Seq)
				seen[en.Seq] = true
			}
		}
		return int64(len(seen)) == lastSeq
	})
	var n, distinct int
	require.NoError(t, e.st.DB.QueryRow(`SELECT COUNT(*), COUNT(DISTINCT file || entry_id) FROM entries WHERE thread_id = ?`, th.ID).Scan(&n, &distinct))
	assert.Equal(t, n, distinct)
	assert.EqualValues(t, lastSeq, n)

	// 吊销：关闭对应主体的连接
	e.rev.fn("device", "dev_d")
	for range d.ch {
	}
}

func TestPresenceFrames(t *testing.T) {
	e := newEnv(t)
	a := e.dial("dev_a")
	th, err := e.svc.Create(t.Context(), threads.CreateParams{Prompt: "focus"})
	require.NoError(t, err)
	syncFrames := func() threads.Watch {
		a.send(map[string]any{"type": "ping"})
		m := a.next(func(m msg) bool { return m.Type == "pong" || m.Type == "error" })
		require.Equal(t, "pong", m.Type)
		return e.svc.Presence.Watch(th.ID, time.Now(), time.Minute)
	}
	for _, invalid := range []map[string]any{
		{"type": "presence", "surface": "web"},
		{"type": "presence", "active": true, "surface": "cli"},
	} {
		a.send(invalid)
		require.Equal(t, "bad_message", a.next(func(m msg) bool { return m.Type == "error" }).Code)
	}
	a.send(map[string]any{"type": "presence", "active": false, "surface": "web"})
	a.send(map[string]any{"type": "focus", "threadId": th.ID})
	assert.False(t, syncFrames().Active)
	assert.True(t, e.svc.Focused(th.ID))
	a.send(map[string]any{"type": "focus", "threadId": nil})
	a.send(map[string]any{"type": "focus", "threadId": th.ID})
	assert.False(t, syncFrames().Active, "取消焦点不丢失活跃状态")
	a.send(map[string]any{"type": "presence", "active": true, "surface": "mobile"})
	assert.True(t, syncFrames().MobileOnly)
	require.NoError(t, a.ws.CloseNow())
	require.Eventually(t, func() bool { return !e.svc.Focused(th.ID) }, 5*time.Second, 10*time.Millisecond)
}

func TestBadTicket(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/?ticket=bad", nil)
	require.Error(t, err)
	assert.Equal(t, 401, resp.StatusCode)
}

// currentSessionID 返回会话目录里最新（文件名按时间戳排序最后）的 omp 会话文件的会话 id 与它的条目 id。
func currentSessionID(t *testing.T, dir string) (string, []string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	require.NoError(t, err)
	if len(files) == 0 {
		return "", nil
	}
	sort.Strings(files)
	data, err := os.ReadFile(files[len(files)-1])
	require.NoError(t, err)
	var sid string
	var entries []string
	for _, line := range strings.Split(string(data), "\n") {
		var e struct {
			Type string `json:"type"`
			ID   string `json:"id"`
		}
		if json.Unmarshal([]byte(line), &e) != nil {
			continue
		}
		switch e.Type {
		case "session":
			sid = e.ID
		case "title":
		default:
			entries = append(entries, e.ID)
		}
	}
	return sid, entries
}

// fork copy（整条会话与给定 entryId 两种）：副本 orb 上的线程换上新的 omp 会话 id，历史条目照搬；源线程的会话不变。
// 共用会话 id 时上游网关按会话粘性调度会把两条线程的请求排进同一个槽位串行执行。
func TestForkCopy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry bool
	}{{"whole", false}, {"entry", true}} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEnv(t)
			ctx := context.Background()
			th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hi"})
			require.NoError(t, err)
			e.waitState(th.ID, threads.StateIdle)
			var leaf *string
			require.Eventually(t, func() bool {
				g, _ := e.svc.Get(ctx, th.ID)
				leaf = g.LeafEntryID
				return leaf != nil
			}, 5*time.Second, 10*time.Millisecond)
			srcDir := filepath.Join(e.orbs.Home(*th.OrbID), ".oryn", "threads", th.ID)
			srcSID, srcEntries := currentSessionID(t, srcDir)
			require.NotEmpty(t, srcSID)

			var at *string
			if tc.entry {
				at = leaf
			}
			child, err := e.svc.Fork(ctx, th.ID, at, "copy")
			require.NoError(t, err)
			require.NotNil(t, child.ParentThreadID)
			assert.Equal(t, th.ID, *child.ParentThreadID)
			var childOrb string
			require.Eventually(t, func() bool {
				g, _ := e.svc.Get(ctx, child.ID)
				if g.OrbID == nil || *g.OrbID == *th.OrbID || g.State != threads.StateIdle {
					return false
				}
				childOrb = *g.OrbID
				return true
			}, 20*time.Second, 20*time.Millisecond)
			assert.Equal(t, []string{*th.OrbID}, e.orbs.Snapshots())
			assert.Contains(t, e.orbs.Calls(), "fs.copyTree")

			childDir := filepath.Join(e.orbs.Home(childOrb), ".oryn", "threads", child.ID)
			var childSID string
			var childEntries []string
			require.Eventually(t, func() bool {
				childSID, childEntries = currentSessionID(t, childDir)
				return childSID != "" && childSID != srcSID
			}, 10*time.Second, 20*time.Millisecond, "副本换上新的会话 id")
			if tc.entry {
				// 到 entryId 为止的分支（分支外的条目不拷）
				assert.Contains(t, childEntries, *leaf, "历史条目照搬到 fork 点")
			} else {
				// 新会话之后 agent 可能再追加自己的记录（模型来源等），所以只比前缀
				require.GreaterOrEqual(t, len(childEntries), len(srcEntries))
				assert.Equal(t, srcEntries, childEntries[:len(srcEntries)], "历史条目照搬")
			}
			sid, _ := currentSessionID(t, srcDir)
			assert.Equal(t, srcSID, sid, "源线程的会话不变")
			// 副本会话目录里的源条目被复制到新线程
			require.Eventually(t, func() bool {
				page, _ := e.svc.Entries(ctx, child.ID, 0, 500)
				return len(entryRoles(t, page.Entries)) >= 4
			}, 10*time.Second, 20*time.Millisecond)
		})
	}
}

// fork copy 期间排队的消息排在 fork 之后：fork 成功时下发到新会话；fork 失败（session_busy）或被取消（success +
// cancelled:true）时副本还开着源会话（同一个会话 id），消息不下发，线程进入 error（fork_failed）。
func TestForkCopyForkGatesQueuedMessages(t *testing.T) {
	for _, mode := range []string{"ok", "busy", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t, "FAKEOMP_FORK_RESULT="+mode)
			ctx := context.Background()
			th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hi"})
			require.NoError(t, err)
			e.waitState(th.ID, threads.StateIdle)
			require.Eventually(t, func() bool { g, _ := e.svc.Get(ctx, th.ID); return g.LeafEntryID != nil }, 5*time.Second, 10*time.Millisecond)
			srcSID, _ := currentSessionID(t, filepath.Join(e.orbs.Home(*th.OrbID), ".oryn", "threads", th.ID))

			// 副本 orb 先不就绪：消息在 agent 启动前排队，就绪后应排在 fork 之后
			e.orbs.Hold(true)
			child, err := e.svc.Fork(ctx, th.ID, nil, "copy")
			require.NoError(t, err)
			var childOrb string
			require.Eventually(t, func() bool {
				g, _ := e.svc.Get(ctx, child.ID)
				if g.OrbID == nil {
					return false
				}
				childOrb = *g.OrbID
				return true
			}, 10*time.Second, 10*time.Millisecond, "副本 orb 已绑定")
			require.NoError(t, e.svc.Command(ctx, child.ID, json.RawMessage(`{"type":"prompt","message":"after fork"}`), func(json.RawMessage) {}))
			e.orbs.Hold(false)
			e.orbs.Release(childOrb)
			childDir := filepath.Join(e.orbs.Home(childOrb), ".oryn", "threads", child.ID)
			// sentIn 返回含排队消息的会话文件的会话 id（没有时为空）
			sentIn := func() string {
				files, _ := filepath.Glob(filepath.Join(childDir, "*.jsonl"))
				for _, f := range files {
					if b, _ := os.ReadFile(f); strings.Contains(string(b), "after fork") {
						for _, line := range strings.Split(string(b), "\n") {
							var h struct{ Type, ID string }
							if json.Unmarshal([]byte(line), &h) == nil && h.Type == "session" {
								return h.ID
							}
						}
					}
				}
				return ""
			}
			if mode == "ok" {
				var in string
				require.Eventually(t, func() bool { in = sentIn(); return in != "" }, 20*time.Second, 20*time.Millisecond)
				assert.NotEqual(t, srcSID, in, "排队的消息下发到 fork 出的新会话")
				return
			}
			require.Eventually(t, func() bool {
				g, _ := e.svc.Get(ctx, child.ID)
				return g.State == threads.StateError && g.Error != nil && g.Error.Cause != nil && *g.Error.Cause == apigen.ForkFailed
			}, 20*time.Second, 20*time.Millisecond, "fork 没完成：线程进入 error（fork_failed）")
			assert.Never(t, func() bool { return sentIn() != "" }, 500*time.Millisecond, 20*time.Millisecond, "排队的消息没有下发到源会话上")
			sid, _ := currentSessionID(t, childDir)
			assert.Equal(t, srcSID, sid, "fork 没成功，副本仍是复制来的源会话")
		})
	}
}

func TestForkShareRequiresAgentSupport(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hi"})
	require.NoError(t, err)
	e.waitState(th.ID, threads.StateIdle)
	require.Eventually(t, func() bool { g, _ := e.svc.Get(ctx, th.ID); return g.LeafEntryID != nil }, 5*time.Second, 10*time.Millisecond)
	// fakeomp 不实现 fork_from：错误原样返回，不建新线程
	_, err = e.svc.Fork(ctx, th.ID, nil, "share")
	var te *threads.Error
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "agent_error", te.Code)
	list, err := e.svc.List(ctx, threads.ListFilter{})
	require.NoError(t, err)
	assert.Len(t, list, 1)
}

func TestBlobFetchedFromOrb(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	data := []byte("\x89PNG\r\n\x1a\nblob body")
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	e.orbs.AddBlob(sha, data)
	th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "look at blob:sha256:" + sha})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, path, err := e.svc.Blob(ctx, sha)
		if err != nil {
			return false
		}
		b, err := os.ReadFile(path)
		return err == nil && string(b) == string(data)
	}, 20*time.Second, 20*time.Millisecond)
	b, _, err := e.svc.Blob(ctx, sha)
	require.NoError(t, err)
	assert.Equal(t, "image/png", b.Mime)
	e.waitState(th.ID, threads.StateIdle)
}

func TestForeignThreadKicksLink(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	t1, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "one"})
	require.NoError(t, err)
	t2, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "two"})
	require.NoError(t, err)
	e.waitState(t1.ID, threads.StateIdle)
	e.waitState(t2.ID, threads.StateIdle)
	ctl := e.orbs.OrbdCtl(*t1.OrbID)
	require.NotNil(t, ctl)
	err = ctl.Call(ctx, "entries.cursors", map[string]string{"threadId": t2.ID}, nil)
	require.Error(t, err)
	select {
	case <-ctl.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("link not closed")
	}
}

// Issue #6：快照与补发批次超过单连接积压预算时照常送达，不以 1008 slow consumer 断开（否则客户端无限重连、线程永远打不开）。
func TestOversizedSnapshotDelivered(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hi"})
	require.NoError(t, err)
	e.waitState(th.ID, threads.StateIdle)
	e.waitMessages(th.ID, 2)
	page, err := e.svc.Entries(ctx, th.ID, 0, 500)
	require.NoError(t, err)
	// 建连之前调小：快照与补发批次都远大于它
	e.hub.MaxPending = 16
	c := e.dial("dev_a")
	c.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": 0})
	snap := c.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.Greater(t, len(snap.raw), 16)
	assert.Equal(t, page.LastSeq, snap.LastSeq)
	ent := c.next(func(m msg) bool { return m.Type == "entries" })
	assert.Equal(t, page.LastSeq, ent.LastSeq)
	assert.Len(t, ent.Entries, len(page.Entries))
}

func TestQueueFullWhileOrbAway(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hi"})
	require.NoError(t, err)
	e.waitState(th.ID, threads.StateIdle)
	// 断开 link：命令进入排队
	e.orbs.Kick(*th.OrbID, "test")
	require.Eventually(t, func() bool { _, ok := e.orbs.Ctl(*th.OrbID); return !ok }, 5*time.Second, 10*time.Millisecond)
	// link 已关不等于线程服务已知晓：它的 agent 流读循环读到流结束、把 agent 置为离线之前，命令仍直接下发
	// （写进已断的流，不报错）。持续发送直到被拒：服务知晓断开后命令开始排队，排满 queueLimit 条即 queue_full。
	frame := json.RawMessage(`{"type":"get_state"}`)
	var lastErr error
	require.Eventually(t, func() bool {
		lastErr = e.svc.Command(ctx, th.ID, frame, func(json.RawMessage) {})
		return lastErr != nil
	}, 10*time.Second, time.Millisecond, "command never rejected")
	var te *threads.Error
	require.ErrorAs(t, lastErr, &te)
	assert.Equal(t, "queue_full", te.Code)
}

func subsequence(xs []string, want ...string) []string {
	var out []string
	i := 0
	for _, x := range xs {
		if i < len(want) && x == want[i] {
			out = append(out, x)
			i++
		}
	}
	return out
}

// ---- M2.6 审查修复 ----

// extraLines 构造 n 条主会话消息行。
func extraLines(n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf(`{"type":"message","id":"x%04d","parentId":null,"message":{"role":"user","content":"x","timestamp":%d}}`, i, i+1)
	}
	return lines
}

func appendViaOrbd(t *testing.T, ctl interface {
	Call(ctx context.Context, method string, params, result any) error
}, threadID, file string, base int64, lines []string) int64 {
	t.Helper()
	end := base
	for _, l := range lines {
		end += int64(len(l) + 1)
	}
	var res struct {
		Accepted bool `json:"accepted"`
	}
	require.NoError(t, ctl.Call(context.Background(), "entries.append", map[string]any{
		"threadId": threadID, "file": file, "baseOffset": base, "endOffset": end, "lines": lines,
	}, &res))
	require.True(t, res.Accepted)
	return end
}

// CP2：补发分批时每批的 lastSeq 只到该批覆盖的 seq；在两批之间断线后以它续传，拿到其余全部条目，无缺口。
// CP11：客户端的 transcriptRev 与当前不同即从头补发（fullReplay）；reset_done 广播 transcript.reset 并递增版本。
func TestCatchUpBatchCursorAndTranscriptRev(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hi"})
	require.NoError(t, err)
	e.waitState(th.ID, threads.StateIdle)
	// total 取自库里当前的 lastSeq：之后不能再有条目入库，否则补发的末尾永远对不上它
	e.waitMessages(th.ID, 4)
	ctl := e.orbs.OrbdCtl(*th.OrbID)
	require.NotNil(t, ctl)
	lines := extraLines(450)
	appendViaOrbd(t, ctl, th.ID, "extra.jsonl", 0, lines)
	page, err := e.svc.Entries(ctx, th.ID, 0, 1)
	require.NoError(t, err)
	total := page.LastSeq
	require.Greater(t, total, int64(400))

	a := e.dial("dev_a")
	a.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": 0})
	snap := a.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.Equal(t, total, snap.LastSeq)
	assert.False(t, snap.FullReplay)
	first := a.next(func(m msg) bool { return m.Type == "entries" })
	require.Len(t, first.Entries, 200)
	assert.Equal(t, first.Entries[199].Seq, first.LastSeq, "首批只覆盖到自己的最后一条")
	require.Less(t, first.LastSeq, total)
	_ = a.ws.CloseNow() // 两批之间断线

	b := e.dial("dev_b")
	b.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": first.LastSeq, "transcriptRev": snap.TranscriptRev})
	bSnap := b.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.False(t, bSnap.FullReplay)
	next := first.LastSeq + 1
	var last int64
	b.next(func(m msg) bool {
		if m.Type != "entries" {
			return false
		}
		for _, en := range m.Entries {
			require.Equal(t, next, en.Seq, "续传无缺口无重复")
			next++
		}
		last = m.LastSeq
		return last == total
	})
	assert.Equal(t, total+1, next)

	// 版本不符：从头补发
	c := e.dial("dev_c")
	c.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": total, "transcriptRev": 7})
	cSnap := c.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.True(t, cSnap.FullReplay)
	assert.Equal(t, int64(1), c.next(func(m msg) bool { return m.Type == "entries" }).Entries[0].Seq)

	// 会话文件重写：只重发前 10 行，其余被删除 → transcript.reset{rev 1}
	require.NoError(t, ctl.Notify("entries.reset", map[string]string{"threadId": th.ID, "file": "extra.jsonl"}))
	appendViaOrbd(t, ctl, th.ID, "extra.jsonl", 0, lines[:10])
	require.NoError(t, ctl.Notify("entries.reset_done", map[string]string{"threadId": th.ID, "file": "extra.jsonl"}))
	reset := c.next(func(m msg) bool { return m.Type == "transcript.reset" })
	assert.Equal(t, int64(1), reset.TranscriptRev)
	// 缺省版本但 afterSeq > 0 且线程已被重写过：同样从头补发
	d := e.dial("dev_d")
	d.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": total})
	dSnap := d.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	assert.True(t, dSnap.FullReplay)
	assert.Equal(t, int64(1), dSnap.TranscriptRev)
}

// M5：orb 主动打开、没有对应 blob.fetch 的 blob 流被拒，内容不落盘。
func TestUnsolicitedBlobRejected(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hi"})
	require.NoError(t, err)
	e.waitState(th.ID, threads.StateIdle)
	data := []byte("unsolicited payload")
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	require.NoError(t, e.orbs.OpenBlob(ctx, *th.OrbID, sha, data))
	_, _, err = e.svc.Blob(ctx, sha)
	var te *threads.Error
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "not_found", te.Code)
}

type denyAll struct{}

func (denyAll) PrincipalValid(context.Context, auth.Principal) (bool, error) { return false, nil }

// H3：票据兑换后、连接登记后复核主体；已吊销的主体拿不到连接。
func TestRevokedPrincipalTicketRefused(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(context.Background(), dir)
	require.NoError(t, err)
	defer st.Close()
	orbs, err := threadstest.NewOrbs(st, fakeompBin, dir+"/orbs")
	require.NoError(t, err)
	defer orbs.Close()
	svc := threads.New(threads.Config{DataDir: dir}, st, orbs)
	defer svc.Close()
	srv := httptest.NewServer(realtime.New(svc, tickets{}, nil, denyAll{}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/?ticket=dev_gone", nil)
	require.NoError(t, err)
	_, _, err = ws.Read(ctx)
	require.Error(t, err)
	assert.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(err))
}

// CP5：fork copy 的阶段持久化。orb 已绑定、会话目录尚未复制时重启 → 新服务复制目录后再启动 agent。
func TestForkCopyResumesAfterRestartBeforeCopy(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hi"})
	require.NoError(t, err)
	e.waitState(th.ID, threads.StateIdle)
	require.Eventually(t, func() bool { g, _ := e.svc.Get(ctx, th.ID); return g.LeafEntryID != nil }, 5*time.Second, 10*time.Millisecond)

	e.orbs.Hold(true)
	child, err := e.svc.Fork(ctx, th.ID, nil, "copy")
	require.NoError(t, err)
	var childOrb string
	require.Eventually(t, func() bool {
		g, _ := e.svc.Get(ctx, child.ID)
		if g.OrbID == nil {
			return false
		}
		childOrb = *g.OrbID
		return true
	}, 10*time.Second, 10*time.Millisecond, "副本 orb 已绑定")

	svc2 := restartThreads(t, e)
	e.orbs.Hold(false)
	e.orbs.Release(childOrb)
	require.Eventually(t, func() bool {
		g, _ := svc2.Get(ctx, child.ID)
		page, _ := svc2.Entries(ctx, child.ID, 0, 500)
		return g.State == threads.StateIdle && len(entryRoles(t, page.Entries)) >= 4
	}, 20*time.Second, 20*time.Millisecond, "重启后复制了源会话目录")
}

// CP5：快照进行中重启 → 新服务从快照阶段续作（建 orb、复制、启动）。
func TestForkCopyResumesAfterRestartDuringSnapshot(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hi"})
	require.NoError(t, err)
	e.waitState(th.ID, threads.StateIdle)
	require.Eventually(t, func() bool { g, _ := e.svc.Get(ctx, th.ID); return g.LeafEntryID != nil }, 5*time.Second, 10*time.Millisecond)

	e.orbs.GateSnapshots(true)
	child, err := e.svc.Fork(ctx, th.ID, nil, "copy")
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(e.orbs.Snapshots()) == 1 }, 5*time.Second, 10*time.Millisecond)
	e.orbs.GateSnapshots(false)
	svc2 := restartThreads(t, e)
	require.Eventually(t, func() bool {
		g, _ := svc2.Get(ctx, child.ID)
		page, _ := svc2.Entries(ctx, child.ID, 0, 500)
		return g.OrbID != nil && *g.OrbID != *th.OrbID && g.State == threads.StateIdle && len(entryRoles(t, page.Entries)) >= 4
	}, 20*time.Second, 20*time.Millisecond, "重启后从快照阶段续作")
	assert.Len(t, e.orbs.Snapshots(), 2, "快照重做一次")
}

// CP5：orb 尚未就绪时重启，已受理的首条提示词照样执行。
func TestStartupPromptRunsAfterRestart(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.orbs.Hold(true)
	th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "durable hello"})
	require.NoError(t, err)
	svc2 := restartThreads(t, e)
	e.orbs.Hold(false)
	e.orbs.Release(*th.OrbID)
	require.Eventually(t, func() bool {
		page, _ := svc2.Entries(ctx, th.ID, 0, 500)
		for _, en := range page.Entries {
			if strings.Contains(string(en.Payload), "durable hello") {
				return true
			}
		}
		return false
	}, 20*time.Second, 20*time.Millisecond, "重启后首条提示词被执行")
}

// restartThreads 关闭旧线程服务，在同一数据库与同一组 orb 上构造新服务（模拟控制面重启）。
func restartThreads(t *testing.T, e *env) *threads.Service {
	t.Helper()
	e.svc.Close()
	e.orbs.Rebind()
	svc := threads.New(threads.Config{DataDir: t.TempDir(), WakeOnFocus: true}, e.st, e.orbs)
	t.Cleanup(svc.Close)
	return svc
}

// sourceRecord 是转录里的一条 Oryn 模型来源记录。
type sourceRecord struct {
	seq  int64
	data map[string]any
}

// modelSources 返回条目里的来源记录（按 seq）与第一条 user 消息的 seq（没有为 0）。
func modelSources(t *testing.T, es []threads.Entry) ([]sourceRecord, int64) {
	t.Helper()
	var out []sourceRecord
	var firstUser int64
	for _, e := range es {
		var p struct {
			CustomType string         `json:"customType"`
			Data       map[string]any `json:"data"`
			Message    struct {
				Role string `json:"role"`
			} `json:"message"`
		}
		require.NoError(t, json.Unmarshal(e.Payload, &p))
		switch {
		case e.Type == "custom" && p.CustomType == "oryn-model-source":
			out = append(out, sourceRecord{seq: e.Seq, data: p.Data})
		case e.Type == "message" && p.Message.Role == "user" && firstUser == 0:
			firstUser = e.Seq
		}
	}
	return out, firstUser
}

// M9.6：就绪后、首条 prompt 之前控制面发 oryn_mark_session_start；WS cmd 的 oryn_select_model 写 role / manual 记录；
// 旧 Core（不认识两条命令）上线程照常就绪、没有任何来源记录、不进 error。
func TestModelSourceEndToEnd(t *testing.T) {
	ctx := context.Background()
	t.Run("新 Core", func(t *testing.T) {
		e := newEnv(t)
		a := e.dial("dev_a")

		// 不带模型：startup 记录，在第一条 user 消息之前
		th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hello"})
		require.NoError(t, err)
		e.waitState(th.ID, threads.StateIdle)
		e.waitMessages(th.ID, 4)
		page, err := e.svc.Entries(ctx, th.ID, 0, 500)
		require.NoError(t, err)
		recs, firstUser := modelSources(t, page.Entries)
		require.Len(t, recs, 1)
		assert.Equal(t, map[string]any{"v": 1.0, "source": "startup", "role": "default", "model": "fake/fake-model"}, recs[0].data)
		require.NotZero(t, firstUser)
		assert.Less(t, recs[0].seq, firstUser, "记录在第一条 user 消息之前")

		// 带模型：manual 记录（不是 startup）
		th2, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hello", Model: &apigen.ModelRef{Provider: "openai", ID: "gpt-6.1-sol"}})
		require.NoError(t, err)
		e.waitState(th2.ID, threads.StateIdle)
		e.waitMessages(th2.ID, 4)
		page2, err := e.svc.Entries(ctx, th2.ID, 0, 500)
		require.NoError(t, err)
		recs2, firstUser2 := modelSources(t, page2.Entries)
		require.Len(t, recs2, 1)
		assert.Equal(t, map[string]any{"v": 1.0, "source": "manual", "model": "openai/gpt-6.1-sol"}, recs2[0].data)
		assert.Less(t, recs2[0].seq, firstUser2)

		// WS cmd：先点 role，再在模型列表手动选同一模型
		a.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": 0})
		a.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": "s1", "frame": map[string]any{"type": "oryn_select_model", "role": "A"}})
		res := a.next(func(m msg) bool { return m.Type == "res" && m.ID == "s1" })
		assert.Contains(t, string(res.Response), `"source":"role"`, string(res.Response))
		a.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": "s2", "frame": map[string]any{"type": "oryn_select_model", "provider": "fake", "modelId": "fake-model"}})
		res = a.next(func(m msg) bool { return m.Type == "res" && m.ID == "s2" })
		assert.Contains(t, string(res.Response), `"source":"manual"`, string(res.Response))
		require.Eventually(t, func() bool {
			page, err := e.svc.Entries(ctx, th.ID, 0, 500)
			require.NoError(t, err)
			recs, _ := modelSources(t, page.Entries)
			return len(recs) == 3
		}, 20*time.Second, 20*time.Millisecond, "两条选择记录入库")
		page, err = e.svc.Entries(ctx, th.ID, 0, 500)
		require.NoError(t, err)
		recs, _ = modelSources(t, page.Entries)
		assert.Equal(t, "role", recs[1].data["source"])
		assert.Equal(t, "A", recs[1].data["role"])
		assert.Equal(t, "manual", recs[2].data["source"])
		_, hasRole := recs[2].data["role"]
		assert.False(t, hasRole, "manual 记录没有 role")
		assert.Equal(t, recs[1].data["model"], recs[2].data["model"], "同一模型、来源不同")

		// 客户端不能冒充控制面发启动标记
		a.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": "m1", "frame": map[string]any{"type": "oryn_mark_session_start"}})
		assert.Equal(t, "managed_by_oryn", a.next(func(m msg) bool { return m.Type == "error" && m.ID == "m1" }).Code)
	})

	t.Run("旧 Core", func(t *testing.T) {
		e := newEnv(t, "FAKEOMP_LEGACY_CORE=1")
		a := e.dial("dev_a")
		th, err := e.svc.Create(ctx, threads.CreateParams{Prompt: "hello"})
		require.NoError(t, err)
		e.waitState(th.ID, threads.StateIdle)
		e.waitMessages(th.ID, 4)
		page, err := e.svc.Entries(ctx, th.ID, 0, 500)
		require.NoError(t, err)
		recs, _ := modelSources(t, page.Entries)
		assert.Empty(t, recs, "旧 Core 不写来源记录")
		for _, en := range page.Entries {
			assert.NotEqual(t, "custom", en.Type)
		}
		got, err := e.svc.Get(ctx, th.ID)
		require.NoError(t, err)
		assert.Equal(t, threads.StateIdle, string(got.State), "未知命令的失败应答不让线程进 error")
		assert.Nil(t, got.Error)

		// 网页据 Unknown command 回退到 set_model
		a.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": "s1", "frame": map[string]any{"type": "oryn_select_model", "role": "A"}})
		res := a.next(func(m msg) bool { return m.Type == "res" && m.ID == "s1" })
		assert.Contains(t, string(res.Response), "Unknown command: oryn_select_model")
	})
}

// live.reset 带 processEnded：客户端据此区分「进程已结束（作废活动快照）」与「同一进程丢帧（重取）」。
func TestLiveResetCarriesProcessEnded(t *testing.T) {
	e := newEnv(t)
	th, err := e.svc.Create(context.Background(), threads.CreateParams{Prompt: "hello"})
	require.NoError(t, err)
	a := e.dial("dev_a")
	a.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": 0})
	a.next(func(m msg) bool { return m.Type == "thread.snapshot" })
	e.hub.LiveReset(th.ID, true)
	a.next(func(m msg) bool {
		return m.Type == "live.reset" && strings.Contains(string(m.raw), `"processEnded":true`)
	})
}
