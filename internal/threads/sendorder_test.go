package threads

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// orderEnv 按先后发消息，看每条写给 Core 时是插话（steer）还是排在后面（followUp）。Core 先交插话、再交排在后面的。
type orderEnv struct {
	*fixture
	th *thread
	a  *agentConn
	n  int
}

func (e *orderEnv) send(typ, text string) {
	e.n++
	e.sendKeyed(e.th.id, fmt.Sprintf("order-key-%d", e.n), fmt.Sprintf(`{"type":%q,"message":%q}`, typ, text), noReply)
}

// how 是正文为 text 的那条写出时的样子。
func (e *orderEnv) how(text string) (got string) {
	for _, fr := range sent(e.a) {
		var m struct{ ID, Type, Message, StreamingBehavior string }
		if json.Unmarshal([]byte(fr), &m) == nil && m.Message == text {
			got = strings.TrimSuffix(m.Type+"/"+m.StreamingBehavior, "/")
			e.respond(e.th, fr, true, `{"agentInvoked":true}`)
		}
	}
	return got
}

// queue 是 Core 推送的排队区。
func (e *orderEnv) queue(steering, followUp []string) {
	lane := func(texts []string) (out []coreQueued) {
		for _, s := range texts {
			out = append(out, coreQueued{ID: "q-" + s, Text: s})
		}
		return out
	}
	b, _ := json.Marshal(map[string]any{"type": "queue_update", "steering": lane(steering), "followUp": lane(followUp)})
	e.s.onFrame(e.ctx, e.th, e.th.orbID, b)
}

// read 是 agent 读到一条：它进了会话。
func (e *orderEnv) read(text string) {
	e.s.onFrame(e.ctx, e.th, e.th.orbID, []byte(fmt.Sprintf(`{"type":"message_start","message":{"role":"user","content":%q}}`, text)))
}

func newOrderEnv(t *testing.T) *orderEnv {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	return &orderEnv{fixture: f, th: th, a: onProc(th, "bootA.1")}
}

// 第 3 条在页面显示「运行中」之后发，是插话；第 2 条在那之前发，被系统排在后面：第 3 条要跟着排，不能抢先。
func TestSteerKeepsSendOrder(t *testing.T) {
	const behind = "prompt/followUp"
	t.Run("前面有系统排着的：跟着排，都读到了才恢复插话", func(t *testing.T) {
		e := newOrderEnv(t)
		e.send("prompt", "一")
		assert.Equal(t, behind, e.how("一"))
		e.read("一")
		e.send("prompt", "二")
		e.queue(nil, []string{"二"})
		assert.Equal(t, behind, e.how("二"))
		e.send("steer", "三")
		e.queue(nil, []string{"二", "三"})
		assert.Equal(t, behind, e.how("三"))
		e.read("二")
		e.send("steer", "四")
		e.queue(nil, []string{"三", "四"})
		assert.Equal(t, behind, e.how("四"), "三还没读到")
		e.read("三")
		e.read("四")
		e.send("steer", "五")
		assert.Equal(t, "steer", e.how("五"))
	})
	t.Run("前一条写出了、还没应答", func(t *testing.T) {
		e := newOrderEnv(t)
		e.send("prompt", "一")
		e.send("steer", "二")
		assert.Equal(t, behind, e.how("二"))
	})
	t.Run("前面只有正在跑的", func(t *testing.T) {
		e := newOrderEnv(t)
		e.send("prompt", "/模板") // 会话里的正文不同，认不出它读到了
		e.how("/模板")
		e.send("steer", "二")
		assert.Equal(t, "steer", e.how("二"))
	})
	t.Run("主人自己选的排队", func(t *testing.T) {
		e := newOrderEnv(t)
		e.send("follow_up", "一")
		e.queue(nil, []string{"一"})
		e.how("一")
		e.send("steer", "二")
		assert.Equal(t, "steer", e.how("二"))
	})
	t.Run("别处派来的在排队", func(t *testing.T) {
		e := newOrderEnv(t)
		_, err := e.s.Deliver(e.ctx, e.th.id, AutoMessage{Text: "派来的"}, nil)
		require.NoError(t, err)
		e.queue(nil, []string{"派来的"})
		assert.Equal(t, behind, e.how("派来的"))
		e.send("steer", "先别动")
		assert.Equal(t, "steer", e.how("先别动"))
	})
	t.Run("前面那条被提前发送", func(t *testing.T) {
		e := newOrderEnv(t)
		e.send("prompt", "一")
		e.queue(nil, []string{"一"})
		e.how("一")
		e.queue([]string{"一"}, nil)
		e.send("steer", "二")
		assert.Equal(t, "steer", e.how("二"))
	})
	t.Run("控制面重启过，前面那条还在 agent 里排着", func(t *testing.T) {
		e := newOrderEnv(t)
		e.send("prompt", "一")
		e.queue(nil, []string{"一"})
		e.how("一")
		require.Eventually(t, func() bool { return e.sendState(e.th.id, "order-key-1") == sendAccepted+"+正文" }, 10*time.Second, 5*time.Millisecond)
		e.fixture = e.restart()
		th, err := e.s.get(e.ctx, e.th.id)
		require.NoError(t, err)
		e.th, e.a = th, fakeAgent(64)
		attach(th, e.a, apigen.AgentStatusReady)
		th.mu.Lock()
		th.rxProc = "bootA.1"
		th.mu.Unlock()
		e.queue(nil, []string{"一"})
		e.send("steer", "二")
		assert.Equal(t, behind, e.how("二"))
	})
}

// 拒绝审批附的说明要赶在拒绝之前读到，所以不排在别的消息后面；但审批在它写出之前已经别处处理了的，不能再告诉 agent「不要做」。
func TestDenyNote(t *testing.T) {
	const ask = `{"type":"extension_ui_request","id":"ui-1","method":"select","title":"Allow tool: bash\nCommand: ls","options":["Approve","Deny"]}`
	note := func(e *orderEnv, reply func(json.RawMessage)) error {
		return e.s.CommandKeyed(e.ctx, e.th.id, "deny-note-1", json.RawMessage(`{"type":"steer","message":"别跑","orynDenies":"ui-1"}`), reply)
	}
	t.Run("前面有系统排着的：仍是插话", func(t *testing.T) {
		e := newOrderEnv(t)
		e.send("prompt", "一")
		e.how("一")
		e.read("一")
		e.frame(e.th, ask)
		e.send("prompt", "二")
		e.queue(nil, []string{"二"})
		e.how("二")
		require.NoError(t, note(e, noReply))
		assert.Equal(t, "steer", e.how("别跑"))
		assert.NotContains(t, strings.Join(sent(e.a), ""), orynDeniesKey)
	})
	t.Run("排着的时候审批已经不在：不写给 agent", func(t *testing.T) {
		e := newOrderEnv(t)
		e.frame(e.th, ask)
		slot := &msgSlot{}
		e.th.mu.Lock()
		e.th.msgOrder = append(e.th.msgOrder, slot)
		e.th.mu.Unlock()
		reply := make(lateReply, 1)
		require.NoError(t, note(e, reply.fn))
		e.frame(e.th, `{"type":"extension_ui_request","id":"x","method":"cancel","targetId":"ui-1"}`)
		e.th.mu.Lock()
		require.False(t, e.th.live.HasUI("ui-1"))
		e.s.readyMsgLocked(e.th, slot, nil, nil)
		e.th.mu.Unlock()
		assert.Equal(t, "ui_resolved", reply.code(t))
		assert.Empty(t, e.how("别跑"))
	})
	t.Run("没写出、重新排队的时候审批已经不在：不写给 agent", func(t *testing.T) {
		e := newOrderEnv(t)
		e.frame(e.th, ask)
		reply := make(lateReply, 1)
		require.NoError(t, note(e, reply.fn))
		wire := frameOf(sent(e.a), "别跑")
		e.frame(e.th, `{"type":"extension_ui_request","id":"x","method":"cancel","targetId":"ui-1"}`)
		before := len(sentOf(e.a, "别跑"))
		e.th.mu.Lock()
		e.s.requeueUnwrittenLocked(e.th, [][]byte{[]byte(wire)})
		e.th.mu.Unlock()
		assert.Equal(t, "ui_resolved", reply.code(t))
		assert.Len(t, sentOf(e.a, "别跑"), before)
	})
	t.Run("没写出、重新排队时审批还在：仍是插话，不排到后面", func(t *testing.T) {
		e := newOrderEnv(t)
		e.send("prompt", "一")
		e.how("一")
		e.read("一")
		e.frame(e.th, ask)
		e.send("prompt", "二")
		e.queue(nil, []string{"二"})
		e.how("二")
		require.NoError(t, note(e, noReply))
		wire := frameOf(sent(e.a), "别跑")
		e.th.mu.Lock()
		e.s.requeueUnwrittenLocked(e.th, [][]byte{[]byte(wire)})
		e.th.mu.Unlock()
		again := sentOf(e.a, "别跑")
		require.Len(t, again, 1)
		assert.Contains(t, again[0], `"type":"steer"`)
	})
	t.Run("还没有结果时核对：不当作送达", func(t *testing.T) {
		e := newOrderEnv(t)
		e.frame(e.th, ask)
		require.NoError(t, note(e, noReply))
		err := e.s.CheckCommand(e.ctx, e.th.id, "deny-note-1", json.RawMessage(`{"type":"steer","message":"别跑","orynDenies":"ui-1"}`), noReply)
		var te *Error
		require.ErrorAs(t, err, &te)
		assert.Equal(t, "send_unconfirmed", te.Code)
	})
	t.Run("别处的作答正在送：不受理", func(t *testing.T) {
		e := newOrderEnv(t)
		e.frame(e.th, ask)
		e.th.mu.Lock()
		e.th.answering = map[string]*uiDelivery{"ui-1": {id: "ui-1"}}
		e.th.mu.Unlock()
		require.ErrorIs(t, note(e, noReply), ErrUIResolved)
		assert.Empty(t, e.how("别跑"))
	})
}
