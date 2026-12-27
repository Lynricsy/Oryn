package realtime_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

type stopEnv struct {
	*env
	th string
	a  *client
	n  int
}

// newStopEnv 开一个线程并让第一条消息停在选择框上（回合一直开着）。
func newStopEnv(t *testing.T, agentEnv ...string) *stopEnv {
	e := newEnv(t, agentEnv...)
	th, err := e.svc.Create(context.Background(), threads.CreateParams{Prompt: "please ask A"})
	require.NoError(t, err)
	s := &stopEnv{env: e, th: th.ID, a: e.dial("dev_a")}
	s.a.send(map[string]any{"type": "sub", "threadId": th.ID, "afterSeq": 0})
	e.waitState(th.ID, "awaiting_input")
	return s
}

// running 等到 after 之后的回合在跑（空串 = 任意一个），返回它。
func (s *stopEnv) running(after string) apigen.RunningTurn {
	s.t.Helper()
	var turn *apigen.RunningTurn
	require.Eventually(s.t, func() bool {
		turn, _ = s.svc.RunningTurn(context.Background(), s.th)
		return turn != nil && turn.ID != after
	}, 20*time.Second, 5*time.Millisecond)
	return *turn
}

func (s *stopEnv) cmd(c *client, key string, frame map[string]any) string {
	s.n++
	id := "s" + string(rune('0'+s.n))
	m := map[string]any{"type": "cmd", "threadId": s.th, "id": id, "frame": frame}
	if key != "" {
		m["key"] = key
	}
	c.send(m)
	return id
}

// outcome 是命令 id 的结果：空串 = 成功，否则为错误码。
func (s *stopEnv) outcome(c *client, id string) string {
	s.t.Helper()
	m := c.next(func(m msg) bool { return m.ID == id && (m.Type == "error" || m.Type == "res") })
	if m.Type == "error" {
		return m.Code
	}
	var r struct {
		Response struct {
			Success     bool
			Code, Error string
		}
	}
	require.NoError(s.t, json.Unmarshal(m.raw, &r))
	if r.Response.Success {
		return ""
	}
	return r.Response.Code
}

func abortFrame(turn string) map[string]any { return map[string]any{"type": "abort", "orynTurn": turn} }

func TestStopOverWebSocket(t *testing.T) {
	s := newStopEnv(t)
	turnA := s.running("")
	assert.True(t, turnA.Verifiable)
	assert.Equal(t, "please ask A", turnA.Text)
	s.cmd(s.a, "", map[string]any{"type": "follow_up", "message": "please ask B"})

	// 旧网页：不带回合标识。拒绝，并另发一条旧网页会显示的错误
	id := s.cmd(s.a, "", map[string]any{"type": "abort"})
	assert.Equal(t, "turn_required", s.outcome(s.a, id))
	m := s.a.next(func(m msg) bool { return m.Type == "error" })
	assert.Equal(t, "turn_required", m.Code)
	assert.Empty(t, m.ID)
	assert.Empty(t, m.ThreadID)
	assert.Equal(t, turnA, s.running(""))

	const key = "0123456789abcdef"
	assert.Empty(t, s.outcome(s.a, s.cmd(s.a, key, abortFrame(turnA.ID))))
	turnB := s.running(turnA.ID)

	// 断线后迟到的：旧客户端不带标识的、同一条停止重复到达、换个键再来，都碰不到 B
	b := s.dial("dev_b")
	b.send(map[string]any{"type": "sub", "threadId": s.th, "afterSeq": 0})
	assert.Equal(t, "turn_required", s.outcome(b, s.cmd(b, "", map[string]any{"type": "abort"})))
	assert.Empty(t, s.outcome(b, s.cmd(b, key, abortFrame(turnA.ID))), "重放原来的应答")
	assert.Equal(t, "turn_changed", s.outcome(b, s.cmd(b, "", abortFrame(turnA.ID))))
	assert.Equal(t, turnB, s.running(""))

	assert.Empty(t, s.outcome(b, s.cmd(b, "", abortFrame(turnB.ID))))
	s.waitState(s.th, "idle")
	assert.Equal(t, "turn_ended", s.outcome(b, s.cmd(b, "", abortFrame(turnB.ID))))
}

// 旧 Core：默认不停；用户确认换到的票只在那条连接上有效，用一次作废；确认时已经换了回合要重新询问。
func TestForcedStopOverWebSocket(t *testing.T) {
	s := newStopEnv(t, "FAKEOMP_LEGACY_CORE=1")
	// 第一条写出时还不知道这个 Core 发不发标识，先算能核对（那时的停止会先扣着）；它答复 get_state 之后才定下来
	turnA := s.running("")
	require.Eventually(t, func() bool {
		turn, err := s.svc.RunningTurn(context.Background(), s.th)
		return err == nil && turn != nil && !turn.Verifiable
	}, 20*time.Second, 5*time.Millisecond, "旧 Core 不能核对")
	turnA.Verifiable = false
	assert.Equal(t, turnA, s.running(""), "只是知道了不能核对，还是同一个回合")
	s.cmd(s.a, "", map[string]any{"type": "follow_up", "message": "please ask B"})
	assert.Equal(t, "stop_unverifiable", s.outcome(s.a, s.cmd(s.a, "", abortFrame(turnA.ID))))

	confirm := func(c *client, turn string) msg {
		c.send(map[string]any{"type": "stop.confirm", "threadId": s.th, "id": "confirm", "turn": turn})
		return c.next(func(m msg) bool { return m.ID == "confirm" })
	}
	force := func(turn string, m msg) map[string]any {
		var tk apigen.WsServerStopTicket
		require.NoError(t, json.Unmarshal(m.raw, &tk))
		require.NotEmpty(t, tk.Ticket)
		return map[string]any{"type": "abort", "orynTurn": turn, "orynForce": tk.Ticket}
	}
	b := s.dial("dev_b")
	frame := force(turnA.ID, confirm(s.a, turnA.ID))
	assert.Equal(t, "stop_expired", s.outcome(b, s.cmd(b, "", frame)), "断线重连后是另一条连接")
	assert.Equal(t, turnA, s.running(""))

	frame = force(turnA.ID, confirm(s.a, turnA.ID))
	assert.Empty(t, s.outcome(s.a, s.cmd(s.a, "", frame)))
	turnB := s.running(turnA.ID)
	assert.Equal(t, "stop_expired", s.outcome(s.a, s.cmd(s.a, "", frame)))
	assert.Equal(t, "turn_changed", confirm(s.a, turnA.ID).Code)
	assert.Equal(t, turnB, s.running(""))
}
