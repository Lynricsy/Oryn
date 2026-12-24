package threads

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 环境准备期间连发、多端同时发的消息：按受理顺序各执行一次。

// busyCore 按 Core 的规则处理写给 agent 的命令：忙时没写怎么排队的 prompt 被拒，写了的与 follow_up 进排队区，前一条结束后接着执行。
type busyCore struct {
	f       *fixture
	th      *thread
	a       *agentConn
	running string
	queue   []coreQueued
	ran     []string
	n       int
	// cut 为真时 agent 照常处理，应答与帧到不了控制面。
	cut bool
	// seen 是按 orynKey 记住的应答：同一条命令再写一次只重放它（oryn-command-dedupe.ts）。
	seen map[string]string
}

// answer 应答一条命令，收下的记住。
func (c *busyCore) answer(fr string, ok bool, data string) {
	c.f.t.Helper()
	if key := frameKey(json.RawMessage(fr)); key != "" && ok {
		if c.seen == nil {
			c.seen = map[string]string{}
		}
		c.seen[key] = data
	}
	if !c.cut {
		c.f.respond(c.th, fr, ok, data)
	}
}

func (c *busyCore) frame(v any) {
	c.f.t.Helper()
	b, err := json.Marshal(v)
	require.NoError(c.f.t, err)
	if !c.cut {
		c.f.s.onFrame(c.f.ctx, c.th, c.th.orbID, b)
	}
}

func (c *busyCore) start(msg string) {
	c.running = msg
	c.ran = append(c.ran, msg)
	c.frame(map[string]any{"type": "agent_start"})
	c.frame(map[string]any{"type": "message_start", "message": map[string]any{"role": "user", "content": msg}})
}

// read 处理流上已有的命令，直到没有新的为止。
func (c *busyCore) read() {
	c.f.t.Helper()
	for frames := sent(c.a); len(frames) > 0; frames = sent(c.a) {
		for _, fr := range frames {
			var m struct{ Type, Message, Objective, StreamingBehavior string }
			require.NoError(c.f.t, json.Unmarshal([]byte(fr), &m))
			if data, ok := c.seen[frameKey(json.RawMessage(fr))]; ok {
				c.f.respond(c.th, fr, true, data)
				continue
			}
			switch {
			case m.Type == "set_goal":
				c.answer(fr, true, `{"enabled":true}`)
				c.start(m.Objective)
			case m.Type == "prompt" && c.running == "":
				c.answer(fr, true, `{}`)
				c.start(m.Message)
			case m.Type == "prompt" && m.StreamingBehavior == "":
				c.answer(fr, false, "")
			case m.Type == "prompt" || m.Type == "follow_up":
				c.n++
				c.queue = append(c.queue, coreQueued{ID: fmt.Sprintf("s%d", c.n), Text: m.Message})
				c.pushQueue()
				c.answer(fr, true, `{}`)
			case m.Type == "get_state":
				c.answer(fr, true, fmt.Sprintf(`{"isStreaming":%t,"isSettled":%t}`, c.running != "", c.running == ""))
			case strings.HasPrefix(m.Type, "set_"):
				c.answer(fr, true, `{"enabled":true}`)
			}
		}
	}
}

func (c *busyCore) pushQueue() {
	c.frame(map[string]any{"type": "queue_update", "steering": []any{}, "followUp": c.queue})
}

// drain 依次结束回合，直到排队区也空了。
func (c *busyCore) drain() []string {
	c.f.t.Helper()
	for c.read(); c.running != ""; c.read() {
		c.running = ""
		c.frame(map[string]any{"type": "agent_end", "messages": []any{}})
		if len(c.queue) == 0 {
			c.frame(map[string]any{"type": "session_settled"})
			continue
		}
		next := c.queue[0]
		c.queue = c.queue[1:]
		c.pushQueue()
		c.start(next.Text)
	}
	return c.ran
}

func (f *fixture) prepare(mode string) string {
	f.t.Helper()
	out, err := f.s.Create(f.ctx, CreateParams{Prompt: "一", StartMode: mode, Title: "T"})
	require.NoError(f.t, err)
	return out.ID
}

func okReply(t *testing.T, got *int) func(json.RawMessage) {
	return func(b json.RawMessage) {
		*got++
		assert.Contains(t, string(b), `"success":true`)
	}
}

// 首条之后接着连发：准备好之后按发送顺序各执行一次，没有一条被拒、退回。准备期间重启控制面也一样。
func TestPromptsDuringPreparationRunInOrder(t *testing.T) {
	want := []string{"一", "二", "三", "四"}
	for _, mode := range []string{"", StartModePlan, StartModeGoal} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("模式=%s/重启=%t", cmp.Or(mode, "无"), restart), func(t *testing.T) {
				f := newFixture(t, Config{})
				id, answered := f.prepare(mode), 0
				for i, msg := range want[1:] {
					f.sendKeyed(id, fmt.Sprintf("prep-key-%d", i), promptText(msg), okReply(t, &answered))
				}
				if restart {
					f = f.restart()
				}
				th := f.loaded(id)
				c := &busyCore{f: f, th: th, a: onProc(th, "bootA.1", f.s)}
				assert.Equal(t, want, c.drain())
				assert.Empty(t, f.copies(id), "没有退回")
				if !restart {
					assert.Equal(t, 3, answered)
				}
				for i := range want[1:] {
					assert.Equal(t, sendDone, f.sendState(id, fmt.Sprintf("prep-key-%d", i)))
				}
			})
		}
	}
}

// 准备失败、重试之后就绪：消息都还排着，顺序不变。进程在命令到达之前就退出（orbd 逐条回「未送达」）的，下一个进程照原来的顺序再收一遍。
func TestPromptsSurviveFailedPreparation(t *testing.T) {
	want := []string{"一", "二", "三", "四"}
	for _, reached := range []bool{false, true} {
		t.Run(fmt.Sprintf("写给过退出的进程=%t", reached), func(t *testing.T) {
			f := newFixture(t, Config{})
			id := f.prepare("")
			for i, msg := range want[1:] {
				f.sendKeyed(id, fmt.Sprintf("fail-key-%d", i), promptText(msg), noReply)
			}
			th := f.loaded(id)
			if reached {
				a := onProc(th, "bootA.1", f.s)
				for _, fr := range sent(a) {
					if typ, cmd, _ := frameHeader(json.RawMessage(fr)); cmd != "" {
						f.s.onFrame(f.ctx, th, th.orbID, []byte(fmt.Sprintf(`{"type":"response","id":%q,"command":%q,"success":false,"error":%q}`, cmd, typ, undeliveredError)))
					}
				}
			}
			th.mu.Lock()
			f.s.setAgentStatusLocked(th, apigen.AgentStatusExited)
			f.s.endProcLocked(th, "agent_exited")
			th.agent = nil
			f.s.markFailedLocked(f.ctx, th, assert.AnError)
			th.mu.Unlock()
			require.Len(t, f.waitingKeys(id), 4, "都还排着")
			assert.Empty(t, f.copies(id))

			th.mu.Lock()
			f.s.clearFailedLocked(th)
			th.mu.Unlock()
			c := &busyCore{f: f, th: th, a: onProc(th, "bootA.2", f.s)}
			assert.Equal(t, want, c.drain())
			assert.Empty(t, f.copies(id))
		})
	}
}

// 两端都以为线程空闲、同时发出：后到的排在前一条后面，不被拒。
func TestConcurrentPromptsQueue(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	c := &busyCore{f: f, th: th, a: onProc(th, "bootA.1")}
	answered := 0
	f.sendKeyed(th.id, "both-key-1", promptText("电脑"), okReply(t, &answered))
	f.sendKeyed(th.id, "both-key-2", promptText("手机"), okReply(t, &answered))
	assert.Equal(t, []string{"电脑", "手机"}, c.drain())
	assert.Equal(t, 2, answered)
	assert.Empty(t, f.copies(th.id))
}

// check 核对 key 那条消息，返回应答或错误码。
func (f *fixture) check(id, key, msg string) string {
	f.t.Helper()
	var got string
	err := f.s.CheckCommand(f.ctx, id, key, json.RawMessage(promptText(msg)), func(b json.RawMessage) {
		var r struct {
			Success bool
			Error   string
		}
		require.NoError(f.t, json.Unmarshal(b, &r))
		got = cmp.Or(r.Error, fmt.Sprint(r.Success))
	})
	var te *Error
	if errors.As(err, &te) {
		return te.Code
	}
	require.NoError(f.t, err)
	return got
}

// 准备期间的消息已落库、回执丢了：核对立即得知已受理，用原来的键重发接上同一条，控制面重启过也一样；各执行一次。
func TestPrepReceiptLost(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("重启=%t", restart), func(t *testing.T) {
			f := newFixture(t, Config{})
			id := f.prepare("")
			f.sendKeyed(id, "lost-key-1", promptText("二"), noReply)
			f.sendKeyed(id, "lost-key-2", promptText("三"), noReply)
			if restart {
				f = f.restart()
			}
			assert.Equal(t, "true", f.check(id, "lost-key-1", "二"))
			answered := 0
			f.sendKeyed(id, "lost-key-1", promptText("二"), okReply(t, &answered))
			f.sendKeyed(id, "lost-key-2", promptText("三"), okReply(t, &answered))
			th := f.loaded(id)
			c := &busyCore{f: f, th: th, a: onProc(th, "bootA.1", f.s)}
			assert.Equal(t, []string{"一", "二", "三"}, c.drain())
			assert.Equal(t, 2, answered)
			assert.Equal(t, "true", f.check(id, "lost-key-2", "三"))
			f.sendKeyed(id, "lost-key-2", promptText("三"), okReply(t, &answered))
			assert.Equal(t, []string{"一", "二", "三"}, c.drain(), "送达之后重发也不再执行")
			assert.Empty(t, f.copies(id))
		})
	}
}

// 落库之前就断线：核对明确说没有收到，迟到的原件也不执行；重新发送执行一次。
func TestPrepNeverReceived(t *testing.T) {
	f := newFixture(t, Config{})
	id := f.prepare("")
	assert.Equal(t, CodeSendNotReceived, f.check(id, "gone-key-1", "二"))
	var late string
	f.sendKeyed(id, "gone-key-1", promptText("二"), func(b json.RawMessage) { late = string(b) })
	assert.Contains(t, late, `"success":false`)
	f.sendKeyed(id, "gone-key-2", promptText("二"), noReply)
	th := f.loaded(id)
	c := &busyCore{f: f, th: th, a: onProc(th, "bootA.1", f.s)}
	assert.Equal(t, []string{"一", "二"}, c.drain())
}

// 已写给 agent、收下的应答还没到控制面就被强杀：重启后核对、重发都接上原来的那条，不吞也不重复。
func TestPrepHandedOverBeforeCrash(t *testing.T) {
	for _, mode := range []string{"", StartModeGoal} {
		t.Run("模式="+cmp.Or(mode, "无"), func(t *testing.T) {
			f := newFixture(t, Config{})
			id := f.prepare(mode)
			f.sendKeyed(id, "kill-key-1", promptText("二"), noReply)
			f.sendKeyed(id, "kill-key-2", promptText("三"), noReply)
			th := f.loaded(id)
			c := &busyCore{f: f, th: th, a: onProc(th, "bootA.1", f.s)}
			c.cut = true
			c.read()
			require.Equal(t, []string{"一"}, c.ran, "agent 收下了")

			f2 := f.restart()
			f2.s.sendCheck = 5 * time.Millisecond
			answered := 0
			for i, msg := range []string{"二", "三"} {
				key := fmt.Sprintf("kill-key-%d", i+1)
				assert.Equal(t, "true", f2.check(id, key, msg))
				f2.sendKeyed(id, key, promptText(msg), okReply(t, &answered))
			}
			c.f, c.th, c.cut = f2, f2.loaded(id), false
			c.a = onProc(c.th, "bootA.1", f2.s)
			assert.Equal(t, []string{"一", "二", "三"}, c.drain())
			assert.Equal(t, 2, answered)
			assert.Empty(t, f2.copies(id))
		})
	}
}

// 同一个键并发提交：只受理一次。
func TestPrepSameKeyTwice(t *testing.T) {
	f := newFixture(t, Config{})
	id := f.prepare("")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			assert.NoError(t, f.s.CommandKeyed(f.ctx, id, "same-key-1", json.RawMessage(promptText("二")), noReply))
		})
	}
	wg.Wait()
	th := f.loaded(id)
	c := &busyCore{f: f, th: th, a: onProc(th, "bootA.1", f.s)}
	assert.Equal(t, []string{"一", "二"}, c.drain())
}
