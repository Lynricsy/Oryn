package threads

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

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
}

func (c *busyCore) frame(v any) {
	c.f.t.Helper()
	b, err := json.Marshal(v)
	require.NoError(c.f.t, err)
	c.f.s.onFrame(c.f.ctx, c.th, c.th.orbID, b)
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
			switch {
			case m.Type == "set_goal":
				c.f.respond(c.th, fr, true, `{"enabled":true}`)
				c.start(m.Objective)
			case m.Type == "prompt" && c.running == "":
				c.f.respond(c.th, fr, true, `{}`)
				c.start(m.Message)
			case m.Type == "prompt" && m.StreamingBehavior == "":
				c.f.respond(c.th, fr, false, "")
			case m.Type == "prompt" || m.Type == "follow_up":
				c.n++
				c.queue = append(c.queue, coreQueued{ID: fmt.Sprintf("s%d", c.n), Text: m.Message})
				c.pushQueue()
				c.f.respond(c.th, fr, true, `{}`)
			case m.Type == "get_state":
				c.f.respond(c.th, fr, true, fmt.Sprintf(`{"isStreaming":%t,"isSettled":%t}`, c.running != "", c.running == ""))
			case strings.HasPrefix(m.Type, "set_"):
				c.f.respond(c.th, fr, true, `{"enabled":true}`)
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

func (f *fixture) loaded(id string) *thread {
	f.t.Helper()
	th, err := f.s.get(f.ctx, id)
	require.NoError(f.t, err)
	return th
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
