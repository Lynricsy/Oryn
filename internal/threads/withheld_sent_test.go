package threads

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 登记打码与写出消息的每一种先后，由假 Core 一步步放行：受理、排进队列、被模型读到、会话静止。

type simEntry struct {
	id, text string
	lane     string
	images   []map[string]string
}

// simCore 扮演 Core：受理之后要处理图片（转码，字节与发出的不同），admit 才排进队列；take 是模型读走整个队列。
type simCore struct {
	q         queueScene
	mu        sync.Mutex
	transit   []simEntry
	queue     []simEntry
	read      []simEntry
	asked     map[string]int
	last      map[string]string // 每种命令最近一条的 id
	n         int
	mute      map[string]bool // 不应答这些命令
	stopServe chan struct{}
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func newSim(t *testing.T, kind string) *simCore {
	q := newQueueScene(t)
	q.s.recallWait = 50 * time.Millisecond
	q.s.SetLibrary(&pathLibrary{q: q.st.Q})
	_, err := q.st.DB.Exec("UPDATE threads SET kind = ? WHERE id = ?", kind, q.th.id)
	require.NoError(t, err)
	for _, id := range []string{aflShot, aflCat} {
		require.NoError(t, q.st.Q.InsertAssistantFile(q.ctx, db.InsertAssistantFileParams{ID: id, Name: "shot.png", Mime: "image/png", Size: 3, Sha256: id, Scope: "conversation", ThreadID: &q.th.id, Source: "upload", CreatedAt: 1}))
	}
	q.th.mu.Lock()
	q.th.kind = kind
	q.th.settled = false
	q.th.mu.Unlock()
	c := &simCore{q: q, asked: map[string]int{}, last: map[string]string{}, mute: map[string]bool{}}
	c.serve()
	return c
}

func (c *simCore) serve() {
	c.stopServe = make(chan struct{})
	go func(q queueScene, stop chan struct{}) {
		for {
			select {
			case line := <-q.a.out:
				c.handle(q, line)
			case <-stop:
				return
			}
		}
	}(c.q, c.stopServe)
	c.q.t.Cleanup(sync.OnceFunc(func() {
		select {
		case <-c.stopServe:
		default:
			close(c.stopServe)
		}
	}))
}

func (c *simCore) handle(q queueScene, line []byte) {
	var m queueFrame
	if json.Unmarshal(line, &m) != nil {
		return
	}
	reply := func(ok bool, data any, reason string) {
		b, _ := json.Marshal(map[string]any{"type": "response", "id": m.ID, "command": m.Type, "success": ok, "data": data, "error": reason})
		q.s.onFrame(q.ctx, q.th, q.th.orbID, b)
	}
	c.mu.Lock()
	c.asked[m.Type]++
	c.last[m.Type] = m.ID
	muted := c.mute[m.Type]
	var data any
	ok, reason := true, ""
	switch m.Type {
	case "prompt", "steer", "follow_up":
		lane := "steering"
		if m.Type == "follow_up" || m.StreamingBehavior == "followUp" {
			lane = "followUp"
		}
		e := simEntry{text: strings.TrimSpace(m.Message), lane: lane}
		for _, img := range m.Images {
			raw, _ := base64.StdEncoding.DecodeString(img["data"])
			e.images = append(e.images, map[string]string{"type": "image", "mimeType": "image/webp", "data": b64("T:" + strings.TrimPrefix(string(raw), "T:"))})
		}
		c.transit = append(c.transit, e)
	case "get_queue":
		data = c.lanes()
	case "queue_remove":
		i := slices.IndexFunc(c.queue, func(e simEntry) bool { return e.id == m.QueueID })
		if i < 0 {
			ok, reason = false, "Unknown queued message id: "+m.QueueID
		} else {
			c.queue = slices.Delete(c.queue, i, i+1)
			data = map[string]any{"removed": true}
		}
	}
	c.mu.Unlock()
	if !muted {
		reply(ok, data, reason)
	}
}

func (c *simCore) lanes() map[string]any {
	out := map[string]any{"steering": []any{}, "followUp": []any{}}
	for _, e := range c.queue {
		out[e.lane] = append(out[e.lane].([]any), map[string]any{"id": e.id, "text": e.text, "images": e.images})
	}
	return out
}

func (c *simCore) frame(v any) {
	b, _ := json.Marshal(v)
	c.q.s.onFrame(c.q.ctx, c.q.th, c.q.th.orbID, b)
}

// admit 让受理了的消息排进队列。
func (c *simCore) admit() {
	c.mu.Lock()
	for _, e := range c.transit {
		c.n++
		e.id = fmt.Sprintf("s%d", c.n)
		c.queue = append(c.queue, e)
	}
	c.transit = nil
	f := c.lanes()
	c.mu.Unlock()
	f["type"] = "queue_update"
	c.frame(f)
}

// take 让模型读走排着的全部消息。
func (c *simCore) take() {
	c.mu.Lock()
	taken := c.queue
	c.queue = nil
	c.read = append(c.read, taken...)
	c.mu.Unlock()
	c.announce(taken)
}

func (c *simCore) announce(taken []simEntry) {
	for _, e := range taken {
		content := []any{map[string]any{"type": "text", "text": e.text}}
		for _, img := range e.images {
			content = append(content, img)
		}
		c.frame(map[string]any{"type": "message_start", "message": map[string]any{"role": "user", "content": content, "timestamp": 1}})
	}
}

// got 是模型收到的、正文含 text 的消息条数与图。
func (c *simCore) got(text string) (n int, images []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.read {
		if strings.Contains(e.text, text) {
			n++
			for _, img := range e.images {
				raw, _ := base64.StdEncoding.DecodeString(img["data"])
				images = append(images, strings.TrimPrefix(string(raw), "T:"))
			}
		}
	}
	return n, images
}

func (c *simCore) count(typ string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.asked[typ]
}

func (c *simCore) waitAsked(typ string, n int) {
	c.q.t.Helper()
	require.Eventually(c.q.t, func() bool { return c.count(typ) >= n }, 10*time.Second, time.Millisecond, "没有收到 %s", typ)
}

func (c *simCore) refs() (shot, cat, key string) {
	if c.q.th.kind == KindWork {
		return attShot, attCat, "orynAttachments"
	}
	return aflShot, aflCat, "orynFiles"
}

func (c *simCore) send(typ, text string) {
	c.q.t.Helper()
	shot, cat, key := c.refs()
	b, _ := json.Marshal(map[string]any{"type": typ, "message": text, key: []string{shot, cat}, "images": []any{
		map[string]string{"type": "image", "mimeType": "image/png", "data": b64("shot"), "orynRef": shot},
		map[string]string{"type": "image", "mimeType": "image/png", "data": b64("cat"), "orynRef": cat},
	}})
	require.NoError(c.q.t, c.q.s.Command(c.q.ctx, c.q.th.id, b, nil))
}

func (c *simCore) redact(ref, mark string) []apigen.WithheldRecall {
	c.q.t.Helper()
	out, err := c.q.setWithheld(c.q.th.id, false, []string{ref}, []string{mark})
	require.NoError(c.q.t, err)
	return out.Recalls
}

func (c *simCore) recalls() []apigen.WithheldRecall {
	c.q.t.Helper()
	d, err := c.q.s.GetComposerDraft(c.q.ctx, c.q.th.id)
	require.NoError(c.q.t, err)
	return d.Withheld.Recalls
}

// status 是现在给主人看的唯一一条结果；没有时为空。
func status(t *testing.T, list []apigen.WithheldRecall) string {
	t.Helper()
	if len(list) == 0 {
		return ""
	}
	require.Len(t, list, 1)
	assert.Equal(t, "look", list[0].Message)
	assert.Equal(t, []string{"shot.png"}, list[0].Images)
	return string(list[0].Status)
}

// restart 换一个控制面，接回同一个 Core。
func (c *simCore) restart() {
	c.q.t.Helper()
	close(c.stopServe)
	c.q.s.Close()
	old := c.q
	f := *old.fixture
	f.s = New(old.s.cfg, old.st, old.orbs)
	c.q.t.Cleanup(f.s.Close)
	f.s.SetSink(f.sink)
	f.s.recallWait = 50 * time.Millisecond
	f.s.SetLibrary(&pathLibrary{q: f.st.Q})
	f.s.SetAttachments(old.s.attach)
	th, err := f.s.get(f.ctx, old.th.id)
	require.NoError(c.q.t, err)
	c.q = queueScene{&f, th, fakeAgent(16), old.replies}
	c.serve()
	th.mu.Lock()
	th.settled = false
	th.agent, th.agentStatus = c.q.a, apigen.AgentStatusReady
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
}

func forEachWay(t *testing.T, fn func(t *testing.T, c *simCore, typ string)) {
	for _, kind := range []string{KindWork, KindAssistant, KindSpace} {
		for _, typ := range []string{"prompt", "steer", "follow_up"} {
			t.Run(kind+"/"+typ, func(t *testing.T) { fn(t, newSim(t, kind), typ) })
		}
	}
}

// expectClean 断言原图没有送达、别的只送达一次、没有剩下的提示。
func (c *simCore) expectClean() {
	c.q.t.Helper()
	c.waitAsked("queue_remove", 1)
	require.Eventually(c.q.t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.transit) == 1 }, 10*time.Second, time.Millisecond, "没有去图补发")
	require.Eventually(c.q.t, func() bool { return len(c.recalls()) == 0 }, 10*time.Second, time.Millisecond)
	c.admit()
	c.take()
	n, images := c.got("look")
	assert.Equal(c.q.t, 1, n)
	assert.Equal(c.q.t, []string{"cat"}, images)
}

// 消息已受理、还没排进队列时打码：队列里查不到它，也不能说成没有要撤回的；排进去之后撤回。
func TestSentInTransitIsTracked(t *testing.T) {
	forEachWay(t, func(t *testing.T, c *simCore, typ string) {
		c.send(typ, "look")
		c.waitAsked(typ, 1)
		shot, _, _ := c.refs()
		out := c.redact(shot, "m1")
		assert.Equal(t, recallPending, status(t, out), "队列里查不到不等于撤回了")
		c.waitAsked("get_queue", 1)
		assert.Equal(t, recallPending, status(t, c.recalls()))
		c.admit()
		c.expectClean()
	})
}

// 同样的次序，模型抢在撤回之前读走了：如实说已被读到，刷新后还在，看过才收起。
func TestSentReadFirstIsReported(t *testing.T) {
	forEachWay(t, func(t *testing.T, c *simCore, typ string) {
		c.send(typ, "look")
		c.waitAsked(typ, 1)
		shot, _, _ := c.refs()
		assert.Equal(t, recallPending, status(t, c.redact(shot, "m1")))
		c.waitAsked("get_queue", 1)
		c.mu.Lock() // 排进去的同时就被取走：撤回只会得到 Unknown id
		taken := c.transit
		c.transit, c.read = nil, append(c.read, taken...)
		taken[0].id = "s1"
		c.queue = taken
		f := c.lanes()
		c.queue = nil
		c.mu.Unlock()
		f["type"] = "queue_update"
		c.frame(f)
		assert.Equal(t, recallPending, status(t, c.recalls()), "没有证据之前不下结论")
		c.announce(taken)
		list := c.recalls()
		require.Equal(t, recallRead, status(t, list))
		n, images := c.got("look")
		assert.Equal(t, 1, n)
		assert.Equal(t, []string{"shot", "cat"}, images)

		c.frame(map[string]any{"type": "session_settled"})
		require.Equal(t, recallRead, status(t, c.recalls()), "会话静止之后还在")
		require.NoError(t, c.q.s.DismissRecall(c.q.ctx, c.q.th.id, list[0].Key))
		assert.Empty(t, c.recalls())
		requireCode(t, c.q.s.DismissRecall(c.q.ctx, c.q.th.id, list[0].Key), CodeRecallNotFound)
	})
}

// 消息刚通过最后一次检查、还没写出时登记打码：登记立刻落盘，不等这条消息；它写出之后照样被跟踪。
func TestRedactBetweenCheckAndWrite(t *testing.T) {
	forEachWay(t, func(t *testing.T, c *simCore, typ string) {
		reached, release := make(chan struct{}), make(chan struct{})
		c.q.s.beforeNote = sync.OnceFunc(func() { close(reached); <-release })
		go c.send(typ, "look")
		<-reached
		shot, _, _ := c.refs()
		done := make(chan []apigen.WithheldRecall, 1)
		go func() { done <- c.redact(shot, "m1") }()
		require.Eventually(t, func() bool { return len(c.q.withheldAmong(shot)) == 1 }, 10*time.Second, time.Millisecond, "登记要先落盘")
		select {
		case out := <-done:
			t.Fatalf("消息去向未定就答复了：%v", out)
		default:
		}
		close(release)
		c.waitAsked(typ, 1)
		assert.Equal(t, recallPending, status(t, <-done))
		c.admit()
		c.expectClean()
	})
}

// 写出之后控制面重启（应答也丢了）：靠写出前落盘的登记接着跟踪，转码过的图也认得出，无关的图照常送达。
func TestSentSurvivesRestart(t *testing.T) {
	forEachWay(t, func(t *testing.T, c *simCore, typ string) {
		for _, m := range []string{"prompt", "steer", "follow_up"} {
			c.mute[m] = true
		}
		c.send(typ, "look")
		c.waitAsked(typ, 1)
		c.mu.Lock()
		clear(c.mute)
		c.mu.Unlock()
		shot, _, _ := c.refs()
		c.restart()
		assert.Equal(t, recallPending, status(t, c.redact(shot, "m1")))
		c.restart()
		assert.Equal(t, recallPending, status(t, c.recalls()))
		c.admit()
		c.expectClean()
	})
}

// 排进队列之后才重启再打码：没有推送可看，仍按登记认图。
func TestQueuedImageKnownAfterRestart(t *testing.T) {
	forEachWay(t, func(t *testing.T, c *simCore, typ string) {
		c.send(typ, "look")
		c.waitAsked(typ, 1)
		c.admit()
		c.restart()
		shot, _, _ := c.refs()
		c.redact(shot, "m1")
		c.expectClean()
	})
}

// 重启后 orbd 重放上一回合的 session_settled：消息还在 Core 里排着，不能当作已经结清。
func TestReplayedSettleKeepsQueuedMessage(t *testing.T) {
	forEachWay(t, func(t *testing.T, c *simCore, typ string) {
		c.send(typ, "look")
		c.waitAsked(typ, 1)
		c.admit()
		c.mu.Lock()
		c.mute["get_state"] = true // 重放的帧排在它的应答前面
		c.mu.Unlock()
		c.restart()
		c.q.th.mu.Lock()
		c.q.th.unsynced = true // 重启前回合在跑：装载时如此，等 get_state 的应答
		c.q.th.mu.Unlock()
		c.frame(map[string]any{"type": "session_settled"})
		shot, _, _ := c.refs()
		c.redact(shot, "m1")
		c.expectClean()
	})
}

// 撤回途中主人点了停止：消息没有写进会话就静止了，不知道读没读到，不能说撤回了。
func TestSentStoppedMeanwhile(t *testing.T) {
	for _, exited := range []bool{false, true} {
		t.Run(map[bool]string{false: "会话静止", true: "agent 退出"}[exited], func(t *testing.T) {
			forEachWay(t, func(t *testing.T, c *simCore, typ string) {
				c.send(typ, "look")
				c.waitAsked(typ, 1)
				shot, _, _ := c.refs()
				assert.Equal(t, recallPending, status(t, c.redact(shot, "m1")))
				c.waitAsked("get_queue", 1)
				if exited {
					c.q.th.mu.Lock()
					c.q.s.endProcLocked(c.q.th, "agent_exited")
					c.q.th.mu.Unlock()
				} else {
					c.frame(map[string]any{"type": "session_settled"})
				}
				assert.Equal(t, recallUnknown, status(t, c.recalls()))
			})
		})
	}
}

// 两台设备同时给两张图各打一次码。
func TestTwoImagesRedactedAtOnce(t *testing.T) {
	forEachWay(t, func(t *testing.T, c *simCore, typ string) {
		c.send(typ, "look")
		c.waitAsked(typ, 1)
		shot, cat, _ := c.refs()
		var wg sync.WaitGroup
		for i, ref := range []string{shot, cat} {
			wg.Go(func() {
				out := c.redact(ref, fmt.Sprintf("m%d", i))
				if assert.Len(t, out, 1) {
					assert.Equal(t, apigen.RecallStatusPending, out[0].Status)
				}
			})
		}
		wg.Wait()
		c.admit()
		c.waitAsked("queue_remove", 1)
		require.Eventually(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.transit) == 1 }, 10*time.Second, time.Millisecond)
		c.admit()
		c.take()
		n, images := c.got("look")
		assert.Equal(t, 1, n)
		assert.Empty(t, images)
		assert.Empty(t, c.recalls())
	})
}

// 没被受理的消息不会被读到：不留下提示。
func TestRejectedMessageIsNotReported(t *testing.T) {
	c := newSim(t, KindWork)
	c.mute["steer"] = true
	c.send("steer", "look")
	c.waitAsked("steer", 1)
	assert.Equal(t, recallPending, status(t, c.redact(attShot, "m1")))
	c.q.th.mu.Lock()
	var id string
	for k, p := range c.q.th.pending {
		if p.cmdType == "steer" {
			id = k
		}
	}
	c.q.th.mu.Unlock()
	c.frame(map[string]any{"type": "response", "id": id, "command": "steer", "success": false, "error": "no"})
	require.Eventually(t, func() bool { return len(c.recalls()) == 0 }, 10*time.Second, time.Millisecond)
}

// 有结果之后只留正文开头，看过就清空。
func TestRecallKeepsOnlyPreview(t *testing.T) {
	c := newSim(t, KindWork)
	c.send("steer", "[Image #1] look\n[Attachment #2: cat.png]"+strings.Repeat("长", 200))
	c.waitAsked("steer", 1)
	c.redact(attShot, "m1")
	c.frame(map[string]any{"type": "session_settled"})
	list := c.recalls()
	require.Len(t, list, 1)
	assert.True(t, strings.HasPrefix(list[0].Message, "look 长"), list[0].Message)
	var kept string
	require.NoError(t, c.q.st.DB.QueryRow("SELECT message FROM sent_images").Scan(&kept))
	assert.LessOrEqual(t, len([]rune(kept)), 81)
	require.NoError(t, c.q.s.DismissRecall(c.q.ctx, c.q.th.id, list[0].Key))
	require.NoError(t, c.q.st.DB.QueryRow("SELECT message FROM sent_images").Scan(&kept))
	assert.Empty(t, kept)
}

// 发给子 agent 的看不到队列：登记那一刻起就说明收不回来，刷新后还在。
func TestSteeredImageIsReported(t *testing.T) {
	c := newSim(t, KindWork)
	reached, release := make(chan struct{}), make(chan struct{})
	b, _ := json.Marshal(map[string]any{"type": "steer_subagent", "subagentId": "Scout", "message": "look", "orynAttachments": []string{attShot},
		"images": []any{map[string]string{"type": "image", "mimeType": "image/png", "data": b64("shot"), "orynRef": attShot}}})
	c.q.s.beforeNote = sync.OnceFunc(func() { close(reached); <-release })
	go func() { assert.NoError(t, c.q.s.Command(c.q.ctx, c.q.th.id, b, nil)) }()
	<-reached
	done := make(chan []apigen.WithheldRecall, 1)
	go func() { done <- c.redact(attShot, "m1") }()
	require.Eventually(t, func() bool { return len(c.q.withheldAmong(attShot)) == 1 }, 10*time.Second, time.Millisecond)
	close(release)
	out := <-done
	require.Equal(t, recallUnknown, status(t, out))
	require.NotNil(t, out[0].SubagentID)
	assert.Equal(t, "Scout", *out[0].SubagentID)
	require.NoError(t, c.q.s.DismissRecall(c.q.ctx, c.q.th.id, out[0].Key))
	assert.Empty(t, c.redact(attShot, "m2"), "看过的不再列出")
}

// 撤回后去图补发的那条还在 Core 里准备时遇到中止，被作废：还给主人一份，不带被遮的图。
func TestRecalledResendVoidedByAbort(t *testing.T) {
	forEachWay(t, func(t *testing.T, c *simCore, typ string) {
		if typ == "prompt" {
			t.Skip("只看排着的消息")
		}
		c.send(typ, "look")
		c.waitAsked(typ, 1)
		c.admit()
		shot, _, _ := c.refs()
		c.redact(shot, "m1")
		c.waitAsked("prompt", 1)
		c.frame(map[string]any{"type": "oryn_turn", "turn": "A"})
		require.NoError(t, c.q.s.Command(c.q.ctx, c.q.th.id, json.RawMessage(`{"type":"abort","orynTurn":"A"}`), noReply))
		c.waitAsked("abort", 1)
		c.mu.Lock()
		c.transit = nil // 作废：不进排队区，也不进会话
		id := c.last["prompt"]
		c.mu.Unlock()
		c.frame(map[string]any{"type": "prompt_result", "id": id, "agentInvoked": true, "status": "aborted"})
		require.Eventually(t, func() bool { return len(c.q.copies(c.q.th.id)) == 1 }, 10*time.Second, time.Millisecond, "没有还给主人")
		back := c.q.copies(c.q.th.id)[0]
		assert.Contains(t, back, "look")
		assert.NotContains(t, back, shot)
	})
}

// settle 等发出的命令都有了应答，会话再静止。
func (c *simCore) settle() {
	c.q.t.Helper()
	require.Eventually(c.q.t, func() bool {
		c.q.th.mu.Lock()
		defer c.q.th.mu.Unlock()
		for _, p := range c.q.th.pending {
			if messageCommands[p.cmdType] {
				return false
			}
		}
		return true
	}, 10*time.Second, time.Millisecond)
	c.frame(map[string]any{"type": "session_settled"})
}

// resendFile 模拟会话文件整个重发（守护进程重启后发现内容对不上）：entries.reset → 从 0 重发 → entries.reset_done。
func (c *simCore) resendFile(entries ...simEntry) {
	c.q.t.Helper()
	p := apigen.LinkCtlEntriesAppendParams{ThreadID: c.q.th.id, File: "s.jsonl"}
	for i, e := range entries {
		content := []any{map[string]any{"type": "text", "text": e.text}}
		for _, img := range e.images {
			content = append(content, img)
		}
		b, _ := json.Marshal(map[string]any{"type": "message", "id": fmt.Sprintf("u%d", i), "parentId": nil, "timestamp": "2026-12-23T00:00:00Z",
			"message": map[string]any{"role": "user", "content": content, "timestamp": 1}})
		p.Lines, p.EndOffset = append(p.Lines, string(b)), p.EndOffset+int64(len(b))+1
	}
	raw, _ := json.Marshal(apigen.LinkCtlEntriesResetParams{ThreadID: c.q.th.id, File: p.File})
	c.q.s.onReset(c.q.ctx, c.q.th.orbID, raw)
	b, _ := json.Marshal(p)
	res, err := c.q.s.onAppend(c.q.ctx, c.q.th.orbID, b)
	require.NoError(c.q.t, err)
	require.True(c.q.t, res.(apigen.LinkCtlEntriesAppendResult).Accepted)
	c.q.s.onResetDone(c.q.ctx, c.q.th.orbID, raw)
}

// 会话记录整个重发一遍，不是模型又读了一遍：撤回的结果不变，不多出、不丢掉提示，打过码的原图仍不可发送。
func TestResentFileKeepsRecalls(t *testing.T) {
	forEachWay(t, func(t *testing.T, c *simCore, typ string) {
		shot, cat, _ := c.refs()
		// 以前发过、已经读完的同一句话同一组图
		c.send(typ, "look")
		c.waitAsked(typ, 1)
		c.admit()
		c.take()
		c.settle()
		old := slices.Clone(c.read)

		c.send(typ, "look")
		c.waitAsked(typ, 2)
		require.Equal(t, recallPending, status(t, c.redact(shot, "m1")))
		c.resendFile(old...)
		assert.Equal(t, recallPending, status(t, c.recalls()), "重发的是旧的那条，不是这条被读到了")
		c.admit()
		c.waitAsked("queue_remove", 1)
		require.Eventually(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return len(c.transit) == 1 }, 10*time.Second, time.Millisecond, "没有去图补发")
		require.Eventually(t, func() bool { return len(c.recalls()) == 0 }, 10*time.Second, time.Millisecond)
		c.admit()
		c.take()
		c.resendFile(c.read...)
		assert.Empty(t, c.recalls(), "撤回了的不再提示")
		n, images := c.got("look")
		assert.Equal(t, 2, n, "重发不会再送一次")
		assert.Equal(t, []string{"shot", "cat", "cat"}, images)
		require.Error(t, CheckWithheld(c.q.ctx, c.q.st.Q, c.q.th.id, []string{shot}))
		require.NoError(t, CheckWithheld(c.q.ctx, c.q.st.Q, c.q.th.id, []string{cat}))
	})
}

// 已经被读到的提示：重发前后都是同一条，看过收起的不会回来。
func TestResentFileKeepsReadNotice(t *testing.T) {
	forEachWay(t, func(t *testing.T, c *simCore, typ string) {
		shot, _, _ := c.refs()
		c.send(typ, "look")
		c.waitAsked(typ, 1)
		require.Equal(t, recallPending, status(t, c.redact(shot, "m1")))
		c.mu.Lock()
		taken := c.transit
		c.transit, c.read = nil, append(c.read, taken...)
		c.mu.Unlock()
		c.announce(taken)
		before := c.recalls()
		require.Equal(t, recallRead, status(t, before))
		c.resendFile(taken...)
		assert.Equal(t, before, c.recalls())
		require.NoError(t, c.q.s.DismissRecall(c.q.ctx, c.q.th.id, before[0].Key))
		c.resendFile(taken...)
		assert.Empty(t, c.recalls())
	})
}

// 主人自己从排队里移走的消息没有送给模型：之后给它的图打码，不说「无法确认是否送达」。
func TestRemovedMessageNotReported(t *testing.T) {
	q := newQueueScene(t)
	q.send("prompt", "先跑着")
	q.answer(q.recv(), nil)
	q.send("steer", "look", attShot, attCat)
	m := q.recv()
	q.answer(m, nil)
	push := func(steering ...map[string]any) {
		b, err := json.Marshal(map[string]any{"type": "queue_update", "steering": steering, "followUp": []any{}})
		require.NoError(t, err)
		q.s.onFrame(q.ctx, q.th, q.th.orbID, b)
	}
	push(map[string]any{"id": "s1", "text": m.Message, "images": m.Images})
	require.NoError(t, q.s.Command(q.ctx, q.th.id, json.RawMessage(`{"type":"queue_remove","queueId":"s1"}`), noReply))
	q.answer(q.recv(), map[string]any{"removed": true})
	push()
	q.redact()
	q.s.onFrame(q.ctx, q.th, q.th.orbID, []byte(`{"type":"session_settled"}`))
	// 环境里的副本在后台删，删完之前会列着「正在删」；那条消息要是没结清，结果是 unknown，不会自己消失
	require.Eventually(t, func() bool {
		left, err := q.st.Q.ListWithheldOrbCopies(q.ctx, q.th.id)
		return err == nil && len(left) == 0
	}, 10*time.Second, time.Millisecond)
	rec, err := getWithheld(q.ctx, q.st.Q, q.th.id)
	require.NoError(t, err)
	assert.NotEmpty(t, rec.Items, "图照样不可发送")
	assert.Empty(t, rec.Recalls)
}
