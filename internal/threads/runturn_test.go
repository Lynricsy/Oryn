package threads

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func (g *stopFixture) command(ctx context.Context, frame string) (<-chan json.RawMessage, error) {
	ch := make(chan json.RawMessage, 1)
	return ch, g.s.Command(ctx, g.th.id, []byte(frame), func(r json.RawMessage) { ch <- r })
}

// oldCore 让控制面从 get_state 得知这个 Core 不发回合标识。
func (g *stopFixture) oldCore() {
	g.th.mu.Lock()
	defer g.th.mu.Unlock()
	g.s.syncTurnLocked(g.th, []byte(`{"isStreaming":false}`))
}

func (g *stopFixture) snapshotTurn() *apigen.RunningTurn {
	g.t.Helper()
	var turn *apigen.RunningTurn
	require.NoError(g.t, g.s.Subscribe(g.ctx, g.th.id, func(s Snapshot) { turn = s.Agent.Turn }))
	return turn
}

func respCode(t *testing.T, ch <-chan json.RawMessage) string {
	t.Helper()
	select {
	case r := <-ch:
		var d struct {
			Success bool
			Code    string
		}
		require.NoError(t, json.Unmarshal(r, &d))
		require.False(t, d.Success)
		return d.Code
	case <-time.After(5 * time.Second):
		t.Fatal("没有应答")
		return ""
	}
}

var stopFrames = map[string]string{
	"abort":                   `{"type":"abort"%s}`,
	"abort_and_restore_queue": `{"type":"abort_and_restore_queue"%s}`,
	"abort_and_deliver_queue": `{"type":"abort_and_deliver_queue"%s}`,
	"abort_and_prompt":        `{"type":"abort_and_prompt","message":"next"%s}`,
}

// 旧客户端的停止不带回合标识：A 在跑时、以及断线迟到 B 在跑时，都明确拒绝，什么也不发给 agent。
func TestStopWithoutTurnRefused(t *testing.T) {
	for typ, format := range stopFrames {
		t.Run(typ, func(t *testing.T) {
			g := newStopFixture(t)
			for _, turn := range []string{"A", "B", ""} {
				g.coreTurn(turn)
				_, err := g.command(g.ctx, fmt.Sprintf(format, ""))
				assert.Equal(t, CodeTurnRequired, stopCode(err))
			}
			assert.Empty(t, sent(g.a))
		})
	}
}

// 停止只对它带的回合生效：当前回合时带着标识交给 Core 再核对一次；换了、结束了都拒绝。
func TestStopBoundToTurn(t *testing.T) {
	for typ, format := range stopFrames {
		t.Run(typ, func(t *testing.T) {
			g := newStopFixture(t)
			g.coreTurn("A")
			frame := fmt.Sprintf(format, `,"orynTurn":"A"`)
			_, err := g.command(g.ctx, frame)
			require.NoError(t, err)
			assert.Contains(t, recvFrame(t, g.a), `"orynTurn":"A"`, "Core 据此在中止的那一刻再比一次")

			g.coreTurn("B")
			_, err = g.command(g.ctx, frame)
			assert.Equal(t, CodeTurnChanged, stopCode(err))
			g.coreTurn("")
			_, err = g.command(g.ctx, frame)
			assert.Equal(t, CodeTurnEnded, stopCode(err))
			assert.Empty(t, sent(g.a))
		})
	}
}

// 受理后排队等 agent（断线、冻结）的停止，写出时已经换了回合就作废，不会停到下一条。
func TestQueuedStopRecheckedOnDispatch(t *testing.T) {
	g := newStopFixture(t)
	g.coreTurn("A")
	g.th.mu.Lock()
	g.th.stopping = true // 命令排队，等同于流不可用
	g.th.mu.Unlock()
	ch, err := g.command(g.ctx, `{"type":"abort","orynTurn":"A"}`)
	require.NoError(t, err)
	assert.Empty(t, sent(g.a))
	g.coreTurn("B")
	g.th.mu.Lock()
	g.th.stopping = false
	g.s.onReadyLocked(g.ctx, g.th)
	g.th.mu.Unlock()
	assert.Equal(t, CodeTurnChanged, respCode(t, ch))
	assert.NotContains(t, typesOf(sent(g.a)), "abort")
}

// Core 核对时已经换了回合：什么也没停。在跑的回合照旧算工作中，也不记成主人中止。
func TestStopRefusedByCore(t *testing.T) {
	for typ, format := range stopFrames {
		t.Run(typ, func(t *testing.T) {
			g := newStopFixture(t)
			g.coreTurn("A")
			g.auto("a", "")
			g.begin(1)
			ch, err := g.command(g.ctx, fmt.Sprintf(format, `,"orynTurn":"A"`))
			require.NoError(t, err)
			f := recvFrame(t, g.a)
			g.coreTurn("B")
			g.frame(`{"type":"response","id":%q,"command":%q,"success":false,"code":"turn_changed","error":"x"}`, idOf(t, f), typ)
			assert.Equal(t, CodeTurnChanged, respCode(t, ch))
			g.th.mu.Lock()
			defer g.th.mu.Unlock()
			assert.True(t, g.th.live.working)
			assert.Empty(t, g.th.stops)
			if typ == "abort_and_prompt" {
				assert.NotEqual(t, sourceOwner, g.th.sourceLocked(), "没发出去的消息不算主人参与")
			}
		})
	}
}

// 旧 Core 不报回合：控制面按同样的规则自己编标识。插话、系统注入、后台结果、自动重试留在同一个回合；下一条输入换回合。
func TestTurnBoundariesOnOldCore(t *testing.T) {
	g := newStopFixture(t)
	g.oldCore()
	g.owner(`{"type":"prompt","message":"first line\n\nmore <oryn-attachments>x</oryn-attachments>"}`)
	first := g.turn()
	require.NotEmpty(t, first, "还没 agent_start（准备、压缩）时已经知道在跑哪一条")
	g.begin(1)
	turn := g.snapshotTurn()
	require.NotNil(t, turn)
	assert.Equal(t, apigen.RunningTurn{ID: first, Text: "first line more", Verifiable: false}, *turn)

	for _, f := range []string{
		`{"type":"message_start","message":{"role":"user","steering":true,"content":"插话","timestamp":2}}`,
		`{"type":"message_start","message":{"role":"user","synthetic":true,"content":"继续","timestamp":3}}`,
		`{"type":"message_start","message":{"role":"custom","customType":"async-result","attribution":"agent","content":"done","timestamp":4}}`,
		`{"type":"message_start","message":{"role":"assistant","content":[],"timestamp":5}}`,
		`{"type":"agent_end","messages":[],"isTerminal":false}`,
		`{"type":"auto_compaction_start","reason":"threshold"}`,
		`{"type":"agent_start"}`,
	} {
		g.frame("%s", f)
		assert.Equal(t, first, g.turn(), f)
	}
	g.frame(`{"type":"message_start","message":{"role":"user","content":[{"type":"text","text":"second"}],"timestamp":6}}`)
	second := g.turn()
	assert.NotEqual(t, first, second)
	assert.Equal(t, "second", g.snapshotTurn().Text)
	g.frame(`{"type":"agent_end","messages":[],"isTerminal":true}`)
	assert.Nil(t, g.snapshotTurn())
}

// Core 自己报回合时只认它的；重连后按 get_state 对齐；丢帧不影响（Core 会核对），进程退出则清空。
func TestTurnFromCore(t *testing.T) {
	g := newStopFixture(t)
	g.th.mu.Lock()
	g.s.syncTurnLocked(g.th, []byte(`{"isStreaming":false,"orynTurn":null}`))
	g.th.mu.Unlock()
	g.owner(`{"type":"prompt","message":"one"}`)
	g.coreTurn("A")
	assert.Equal(t, &apigen.RunningTurn{ID: "A", Text: "one", Verifiable: true}, g.snapshotTurn(), "准备阶段就认得出是哪一条")
	g.begin(1)
	g.input(2)
	assert.Equal(t, &apigen.RunningTurn{ID: "A", Text: "one", Verifiable: true}, g.snapshotTurn())
	g.th.mu.Lock()
	g.s.loseTurnLocked(g.th, false)
	assert.Equal(t, "A", g.th.turn.id)
	g.s.syncTurnLocked(g.th, []byte(`{"isStreaming":true,"orynTurn":"B"}`))
	assert.Equal(t, "B", g.th.turn.id)
	g.s.syncTurnLocked(g.th, []byte(`{"isStreaming":false,"orynTurn":null}`))
	assert.Empty(t, g.th.turn.id)
	g.s.syncTurnLocked(g.th, []byte(`{"isStreaming":true,"orynTurn":"C"}`))
	g.s.loseTurnLocked(g.th, true)
	assert.Empty(t, g.th.turn.id)
	g.th.mu.Unlock()
}

// Core 算好状态之后、写出之前，刚受理的输入先报了回合：过时的状态不能把它清掉，否则这一整个回合都停不了。之后没再报过的照常按状态对齐。
func TestStaleStateKeepsTurn(t *testing.T) {
	g := newStopFixture(t)
	g.s.refreshState(g.th)
	ask := g.next(`"get_state"`)
	g.owner(`{"type":"prompt","message":"one"}`)
	g.coreTurn("A")
	g.respond(g.th, ask, true, `{"isStreaming":false,"isSettled":true,"orynTurn":null}`)
	assert.Equal(t, &apigen.RunningTurn{ID: "A", Text: "one", Verifiable: true}, g.snapshotTurn())
	turn, err := g.s.RunningTurn(g.ctx, g.th.id)
	require.NoError(t, err)
	assert.Equal(t, "A", turn.ID)

	g.s.refreshState(g.th)
	g.respond(g.th, g.next(`"get_state"`), true, `{"isStreaming":true,"orynTurn":"B"}`)
	assert.Equal(t, "B", g.turn())
}

// 查询途中报过的回合已经结束，或之后的变化没有收到（丢帧）：都不留下旧标识，下一个回合开始后停得住的是它。
func TestEndedTurnNotKept(t *testing.T) {
	const idle = `{"isStreaming":false,"isSettled":true,"orynTurn":null}`
	g := newStopFixture(t)
	g.s.refreshState(g.th)
	ask := g.next(`"get_state"`)
	g.coreTurn("A")
	g.coreTurn("")
	g.respond(g.th, ask, true, idle)
	assert.Nil(t, g.snapshotTurn(), "开始又结束了")

	g.s.refreshState(g.th)
	ask = g.next(`"get_state"`)
	g.coreTurn("B")
	g.s.onFramesLost(g.ctx, g.th) // B 结束的那一帧丢了
	g.respond(g.th, ask, true, `{"isStreaming":true,"orynTurn":"B"}`)
	g.respond(g.th, g.next(`"get_state"`), true, idle)
	assert.Nil(t, g.snapshotTurn(), "以丢帧之后重新问到的为准")

	g.coreTurn("C")
	assert.Equal(t, CodeTurnChanged, errCode(g.s.Command(g.ctx, g.th.id, []byte(`{"type":"abort","orynTurn":"B"}`), noReply)))
	assert.Equal(t, "C", g.turn())
}

// 控制面刚重启、还没从 agent 取到状态：带着重启前标识的停止不能说「已经结束」（它多半还在跑），只说现在停不了；取到之后照常核对。
func TestStopBeforeResyncNotCalledEnded(t *testing.T) {
	g := newStopFixture(t)
	g.owner(`{"type":"prompt","message":"one"}`)
	g.coreTurn("A")
	g.begin(1)
	stop := func() string {
		return stopCode(g.s.Command(g.ctx, g.th.id, []byte(`{"type":"abort","orynTurn":"A"}`), noReply))
	}
	g.th.mu.Lock()
	g.th.turn, g.th.unsynced = activeTurn{}, true
	g.th.mu.Unlock()
	assert.Equal(t, CodeAgentUnavailable, stop())

	g.th.mu.Lock()
	g.th.unsynced = false
	g.th.mu.Unlock()
	g.coreTurn("A")
	assert.Empty(t, stop())
	assert.Contains(t, recvFrame(t, g.a), `"orynTurn":"A"`)

	g.coreTurn("")
	g.frame(`{"type":"agent_end","messages":[],"isTerminal":true}`)
	g.frame(`{"type":"session_settled"}`)
	assert.Equal(t, CodeTurnEnded, stop())
}

// 旧 Core 丢过帧：缺口里可能换过回合，先前的标识作废。
func TestOldCoreTurnLostOnGap(t *testing.T) {
	g := newStopFixture(t)
	g.oldCore()
	g.begin(1)
	old := g.turn()
	g.th.mu.Lock()
	g.s.loseTurnLocked(g.th, false)
	g.s.syncTurnLocked(g.th, []byte(`{"isStreaming":true}`))
	g.th.mu.Unlock()
	assert.NotEmpty(t, g.turn())
	assert.NotEqual(t, old, g.turn())
}

func (g *stopFixture) ticket(conn, turn string) (string, error) {
	id, _, err := g.s.StopTicket(g.ctx, g.th.id, conn, turn)
	return id, err
}

func forced(turn, ticket string) string {
	return fmt.Sprintf(`{"type":"abort","orynTurn":%q,"orynForce":%q}`, turn, ticket)
}

// 旧 Core 不能核对：默认不停；用户当场确认后停得住，发出去的是旧 Core 认识的命令。票只能用一次。
func TestForcedStop(t *testing.T) {
	g := newStopFixture(t)
	g.oldCore()
	g.begin(1)
	a := g.turn()
	ctx := WithConn(g.ctx, "c1")
	_, err := g.command(ctx, string(g.abort()))
	assert.Equal(t, CodeStopUnverifiable, stopCode(err))
	assert.Empty(t, sent(g.a))

	tk, err := g.ticket("c1", a)
	require.NoError(t, err)
	_, err = g.command(ctx, forced(a, tk))
	require.NoError(t, err)
	f := recvFrame(t, g.a)
	assert.NotContains(t, f, "orynTurn")
	assert.NotContains(t, f, "orynForce")
	assert.Equal(t, []string{"abort"}, typesOf([]string{f}))
	_, err = g.command(ctx, forced(a, tk))
	assert.Equal(t, CodeStopExpired, stopCode(err), "重复到达")
	assert.Empty(t, sent(g.a))
}

// 强制停止的票：换了连接、过期、编的、或确认时已经换了回合，都不停。
func TestForcedStopRefused(t *testing.T) {
	setup := func(t *testing.T) (*stopFixture, string, string) {
		g := newStopFixture(t)
		g.oldCore()
		g.begin(1)
		a := g.turn()
		tk, err := g.ticket("c1", a)
		require.NoError(t, err)
		return g, a, tk
	}
	check := func(t *testing.T, g *stopFixture, conn, frame, code string) {
		t.Helper()
		_, err := g.command(WithConn(g.ctx, conn), frame)
		assert.Equal(t, code, stopCode(err))
		assert.Empty(t, sent(g.a))
	}
	t.Run("重连后迟到", func(t *testing.T) {
		g, a, tk := setup(t)
		check(t, g, "c2", forced(a, tk), CodeStopExpired)
	})
	t.Run("过期", func(t *testing.T) {
		g, a, tk := setup(t)
		g.th.mu.Lock()
		g.th.stopTicket.until = time.Now()
		g.th.mu.Unlock()
		check(t, g, "c1", forced(a, tk), CodeStopExpired)
	})
	t.Run("编的票", func(t *testing.T) {
		g, a, _ := setup(t)
		check(t, g, "c1", forced(a, "x"), CodeStopExpired)
	})
	t.Run("确认框开着时换了回合", func(t *testing.T) {
		g, a, tk := setup(t)
		g.input(2)
		g.input(3)
		check(t, g, "c1", forced(a, tk), CodeTurnChanged)
		_, err := g.ticket("c1", a)
		assert.Equal(t, CodeTurnChanged, stopCode(err), "要重新询问")
	})
	t.Run("agent 不可用时不排队", func(t *testing.T) {
		g, a, tk := setup(t)
		g.th.mu.Lock()
		g.th.stopping = true
		g.th.mu.Unlock()
		check(t, g, "c1", forced(a, tk), CodeAgentUnavailable)
		g.th.mu.Lock()
		assert.Empty(t, g.th.queue)
		g.th.mu.Unlock()
	})
	t.Run("能核对的 agent 用不着", func(t *testing.T) {
		g := newStopFixture(t)
		g.coreTurn("A")
		_, err := g.ticket("c1", "A")
		assert.Equal(t, "invalid", stopCode(err))
	})
}

// 强制停止写出后断线：没写出去的作废，写出去但没确认收到的重连时不补发；普通停止带着标识，照常补发。
func TestForcedStopNotResent(t *testing.T) {
	g := newStopFixture(t)
	g.oldCore()
	g.begin(1)
	a := g.turn()
	ctx := WithConn(g.ctx, "c1")
	send := func() (string, <-chan json.RawMessage) {
		tk, err := g.ticket("c1", a)
		require.NoError(t, err)
		ch, err := g.command(ctx, forced(a, tk))
		require.NoError(t, err)
		return recvFrame(t, g.a), ch
	}
	f, _ := send()
	lines := [][]byte{[]byte(f), []byte(`{"id":"other","type":"steer","message":"m"}`)}
	g.th.mu.Lock()
	expireOnceLocked(g.th, lines)
	g.th.mu.Unlock()
	assert.Equal(t, []string{"oryn_stop_expired", "steer"}, typesOf([]string{string(lines[0]), string(lines[1])}))
	assert.Equal(t, idOf(t, f), idOf(t, string(lines[0])), "命令计数与应答照旧对得上")

	f, ch := send()
	g.th.mu.Lock()
	g.s.requeueUnwrittenLocked(g.th, [][]byte{[]byte(f)})
	assert.Empty(t, g.th.queue)
	g.th.mu.Unlock()
	assert.Equal(t, CodeAgentUnavailable, respCode(t, ch))
	assert.Empty(t, sent(g.a))
}

// 暂持的「中断并发送」放出时原来的回合早已结束：按普通后续消息发，不中断那时在跑的。
func TestHeldAbortAndPromptBecomesFollowUp(t *testing.T) {
	g := newStopFixture(t)
	g.th.mu.Lock()
	g.th.swapHeld = []*heldCmd{{frame: []byte(`{"type":"abort_and_prompt","message":"m","orynHeld":true,"orynHoldId":"hld_1"}`), p: &pendingCmd{cmdType: "abort_and_prompt"}}}
	g.s.releaseHeldLocked(g.ctx, g.th)
	g.th.mu.Unlock()
	f := recvFrame(t, g.a)
	assert.Contains(t, f, `"type":"prompt"`)
	assert.Contains(t, f, `"streamingBehavior":"followUp"`)
}

// 带回合标识的停止只停那个回合：附件还在投递的那条不受影响，重启后照样送。
func TestBoundStopLeavesWaiting(t *testing.T) {
	g := newStopFixture(t)
	g.s.SetAttachments(&stubAttachments{deliver: func(ctx context.Context, _ []string) ([]DeliveredAttachment, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	g.coreTurn("A")
	g.attachment(attPlain, &g.th.id)
	g.sendKeyed(g.th.id, "bound-key-1", `{"type":"prompt","message":"排着的","streamingBehavior":"followUp","orynAttachments":["`+attPlain+`"]}`, noReply)
	require.Equal(t, []string{"bound-key-1"}, g.waitingKeys(g.th.id))
	require.NoError(t, g.s.Command(g.ctx, g.th.id, json.RawMessage(`{"type":"abort","orynTurn":"A"}`), nil))
	assert.Contains(t, recvFrame(t, g.a), `"abort"`)
	assert.Equal(t, []string{"bound-key-1"}, g.waitingKeys(g.th.id))

	f2 := g.restart()
	f2.s.SetAttachments(&stubAttachments{deliver: func(context.Context, []string) ([]DeliveredAttachment, error) {
		return []DeliveredAttachment{{ID: attPlain, Path: "/tmp/p.png", Mime: "image/png", Size: 1}}, nil
	}})
	th2, err := f2.s.get(f2.ctx, g.th.id)
	require.NoError(t, err)
	a := onProc(th2, "bootA.1", f2.s)
	assert.Contains(t, recvUntil(t, a, "排着的"), "/tmp/p.png")
	assert.Empty(t, f2.copies(g.th.id))
}

func recvUntil(t *testing.T, a *agentConn, text string) string {
	t.Helper()
	for {
		if f := recvFrame(t, a); strings.Contains(f, text) {
			return f
		}
	}
}

// 助手的停止同样只对它说的回合生效，并等到 agent 的答复；agent 不能核对时它不能强制。
func TestStopByAssistant(t *testing.T) {
	g := newStopFixture(t)
	g.oldCore()
	g.begin(1)
	assert.Equal(t, CodeStopUnverifiable, stopCode(byAssistant(g, g.turn())))
	assert.Equal(t, CodeTurnRequired, stopCode(byAssistant(g, "")))
	g.coreTurn("A")
	assert.Equal(t, CodeTurnChanged, stopCode(byAssistant(g, "Z")))
	assert.Empty(t, sent(g.a))
	done := make(chan error, 1)
	go func() { done <- byAssistant(g, "A") }()
	f := recvFrame(t, g.a)
	g.frame(`{"type":"response","id":%q,"command":"abort","success":false,"code":"turn_ended","error":"x"}`, idOf(t, f))
	assert.Equal(t, CodeTurnEnded, stopCode(<-done))
}

func byAssistant(g *stopFixture, turn string) error {
	_, err := g.s.StopByAssistant(g.ctx, g.th.id, turn)
	return err
}

// 目标或循环的两轮之间：没有回合在跑也停得住，取消的是排好的下一轮；针对刚结束那条的停止同样算数，更早的不算。
func TestStopScheduledContinuation(t *testing.T) {
	g := newStopFixture(t)
	g.coreTurn("A")
	g.frame("%s", `{"type":"message_start","message":{"role":"user","content":"ship it","timestamp":1}}`)
	g.frame("%s", `{"type":"message_end","message":{"role":"user","content":"ship it","timestamp":1}}`)
	next := `{"type":"oryn_turn","turn":null,"next":{"id":"n1","kind":"goal","after":"A"}}`
	g.frame("%s", next)
	g.th.mu.Lock()
	run := g.th.runningTurn()
	g.th.mu.Unlock()
	require.NotNil(t, run)
	assert.Equal(t, "n1", run.ID)
	assert.Equal(t, "ship it", run.Text, "续跑的还是那一条")
	assert.Equal(t, apigen.RunningTurnContinues("goal"), deref(run.Continues))

	assert.Equal(t, CodeTurnChanged, stopCode(byAssistant(g, "Z")))
	for _, id := range []string{"n1", "A"} {
		type result struct {
			cancelled string
			err       error
		}
		done := make(chan result, 1)
		go func() {
			c, err := g.s.StopByAssistant(g.ctx, g.th.id, id)
			done <- result{c, err}
		}()
		f := recvFrame(t, g.a)
		assert.Contains(t, f, `"orynTurn":"`+id+`"`)
		g.frame(`{"type":"response","id":%q,"command":"abort","success":true,"data":{"orynCancelled":"goal"}}`, idOf(t, f))
		assert.Equal(t, result{cancelled: "goal"}, <-done)
	}

	// 下一轮开始：换标识、不再是「即将继续」，对上一条的停止不再算数
	g.coreTurn("B")
	g.th.mu.Lock()
	run = g.th.runningTurn()
	g.th.mu.Unlock()
	assert.Nil(t, run.Continues)
	assert.Equal(t, "ship it", run.Text)
	assert.Equal(t, CodeTurnChanged, stopCode(byAssistant(g, "A")))
}

// 新进程的第一条写出时还不知道它的 Core 发不发标识：这期间点的停止先不写给 agent，那条开始执行、对上了才带着 Core 的标识停它。
func TestStopFirstTurnOfProcess(t *testing.T) {
	const ended = `{"type":"message_end","message":{"role":%q,"content":%q,"timestamp":1}}`
	setup := func(t *testing.T) (*stopFixture, string, <-chan json.RawMessage) {
		g := newStopFixture(t)
		g.owner(`{"type":"prompt","message":"one"}`)
		turn := g.snapshotTurn()
		require.NotNil(t, turn)
		assert.True(t, turn.Verifiable, "新环境不能说成不能核对")
		_, err := g.ticket("c1", turn.ID)
		assert.Equal(t, "invalid", stopCode(err), "用不着强制")
		ch, err := g.command(g.ctx, `{"type":"abort","orynTurn":"`+turn.ID+`"}`)
		require.NoError(t, err)
		assert.Empty(t, sent(g.a))
		return g, turn.ID, ch
	}
	refused := func(t *testing.T, g *stopFixture, ch <-chan json.RawMessage, code string) {
		t.Helper()
		assert.Equal(t, code, codeOf(t, <-ch))
		assert.NotContains(t, strings.Join(sent(g.a), "\n"), `"abort"`)
	}
	t.Run("对上了就停它", func(t *testing.T) {
		g, cp, _ := setup(t)
		g.coreTurn("A")
		assert.Empty(t, sent(g.a), "还没证实是同一条")
		g.frame(ended, "user", "one")
		assert.Contains(t, recvFrame(t, g.a), `"orynTurn":"A"`)
		_, err := g.command(g.ctx, `{"type":"abort","orynTurn":"`+cp+`"}`)
		require.NoError(t, err)
		assert.Contains(t, recvFrame(t, g.a), `"orynTurn":"A"`, "页面还没换上新标识时再点一次")
		g.coreTurn("B")
		_, err = g.command(g.ctx, `{"type":"abort","orynTurn":"`+cp+`"}`)
		assert.Equal(t, CodeTurnChanged, stopCode(err))
	})
	t.Run("Core 先自己开了别的回合", func(t *testing.T) {
		g, _, ch := setup(t)
		g.coreTurn("X")
		g.frame(ended, "custom", "background result")
		refused(t, g, ch, CodeTurnChanged)
	})
	t.Run("那个回合结束了也没对上", func(t *testing.T) {
		g, _, ch := setup(t)
		g.coreTurn("X")
		g.coreTurn("")
		refused(t, g, ch, CodeTurnEnded)
	})
	t.Run("状态比它早", func(t *testing.T) {
		g, cp, _ := setup(t)
		g.th.mu.Lock()
		g.s.syncTurnLocked(g.th, []byte(`{"isStreaming":false,"orynTurn":null}`))
		g.th.mu.Unlock()
		assert.Equal(t, cp, g.turn())
		g.coreTurn("A")
		g.frame(ended, "user", "one")
		assert.Contains(t, recvFrame(t, g.a), `"orynTurn":"A"`)
	})
	t.Run("旧 Core 照旧要确认", func(t *testing.T) {
		g, cp, ch := setup(t)
		g.th.mu.Lock()
		g.s.syncTurnLocked(g.th, []byte(`{"isStreaming":true}`))
		g.th.mu.Unlock()
		refused(t, g, ch, CodeStopUnverifiable)
		assert.Equal(t, &apigen.RunningTurn{ID: cp, Text: "one"}, g.snapshotTurn())
	})
	t.Run("没有引起执行", func(t *testing.T) {
		g, _, ch := setup(t)
		g.th.mu.Lock()
		g.s.abandonTurnLocked(g.th)
		g.th.mu.Unlock()
		refused(t, g, ch, CodeTurnEnded)
	})
	t.Run("丢过帧", func(t *testing.T) {
		g, _, ch := setup(t)
		g.s.onFramesLost(g.ctx, g.th)
		refused(t, g, ch, CodeAgentUnavailable)
	})
}

func codeOf(t *testing.T, resp json.RawMessage) string {
	t.Helper()
	var r struct {
		Success bool
		Code    string
	}
	require.NoError(t, json.Unmarshal(resp, &r))
	assert.False(t, r.Success)
	return r.Code
}

// 刚建好线程的页面第一下点停止就停，凭的是「已证实开启这个回合的是首条消息」：首条很快结束、别的回合已经开始时不能这样标，不论它是谁开的。
func TestFirstTurnMarked(t *testing.T) {
	const ended = `{"type":"message_end","message":{"role":%q,"content":%q,"timestamp":1}}`
	first := func(g *stopFixture) (string, bool) {
		run := g.snapshotTurn()
		if run == nil {
			return "", false
		}
		return run.ID, run.First != nil && *run.First
	}
	start := func(t *testing.T, known bool) *stopFixture {
		f := newFixture(t, Config{})
		out, err := f.s.Create(f.ctx, CreateParams{Prompt: "one"})
		require.NoError(t, err)
		th, err := f.s.get(f.ctx, out.ID)
		require.NoError(t, err)
		g := &stopFixture{fixture: f, th: th, a: fakeAgent(16)}
		attach(th, g.a, apigen.AgentStatusReady)
		if known { // 首条写出之前 Core 已经报过标识
			th.mu.Lock()
			f.s.syncTurnLocked(th, []byte(`{"isStreaming":false,"orynTurn":null}`))
			th.mu.Unlock()
		}
		th.mu.Lock()
		f.s.onReadyLocked(f.ctx, th)
		th.mu.Unlock()
		sent(g.a)
		return g
	}
	for _, known := range []bool{false, true} {
		t.Run(fmt.Sprintf("Core 已知=%v", known), func(t *testing.T) {
			g := start(t, known)
			if !known {
				_, ok := first(g)
				assert.True(t, ok, "临时标识就是给它编的")
			}
			g.coreTurn("A")
			id, ok := first(g)
			assert.Equal(t, "A", id)
			assert.False(t, ok, "还没证实")
			g.frame(ended, "user", "one")
			_, ok = first(g)
			assert.True(t, ok)
		})
		for name, next := range map[string]func(g *stopFixture){
			"主人排的":   func(g *stopFixture) { g.coreTurn("B"); g.frame(ended, "user", "two") },
			"自动续跑":   func(g *stopFixture) { g.coreTurn("B"); g.frame(ended, "custom", "keep going") },
			"正文相同":   func(g *stopFixture) { g.coreTurn("B"); g.frame(ended, "user", "one") },
			"还没看到输入": func(g *stopFixture) { g.coreTurn("B") },
		} {
			t.Run(fmt.Sprintf("Core 已知=%v/换成%s", known, name), func(t *testing.T) {
				g := start(t, known)
				g.coreTurn("A")
				g.frame(ended, "user", "one")
				g.coreTurn("")
				next(g)
				id, ok := first(g)
				assert.Equal(t, "B", id)
				assert.False(t, ok)
			})
		}
		t.Run(fmt.Sprintf("Core 已知=%v/首条没开始执行就停了", known), func(t *testing.T) {
			g := start(t, known)
			g.coreTurn("A")
			g.coreTurn("C")
			g.frame(ended, "user", "three")
			g.coreTurn("B")
			g.frame(ended, "user", "one")
			_, ok := first(g)
			assert.False(t, ok, "中间跑过别的，正文相同也不算")
		})
		t.Run(fmt.Sprintf("Core 已知=%v/Core 先开了别的回合", known), func(t *testing.T) {
			g := start(t, known)
			g.coreTurn("X")
			g.frame(ended, "user", "from elsewhere")
			_, ok := first(g)
			assert.False(t, ok)
		})
		t.Run(fmt.Sprintf("Core 已知=%v/丢过帧", known), func(t *testing.T) {
			g := start(t, known)
			g.s.onFramesLost(g.ctx, g.th)
			g.coreTurn("B")
			g.frame(ended, "user", "one")
			_, ok := first(g)
			assert.False(t, ok, "中间可能换过回合，证实不了")
		})
	}
}

// 「不等了」同样不跨断线：重连后不重发、没写出的直接报错，免得停掉下一轮的重试。
func TestAbortRetryNotResentAfterReconnect(t *testing.T) {
	g := newStopFixture(t)
	send := func() (string, <-chan json.RawMessage) {
		ch, err := g.command(g.ctx, `{"type":"abort_retry"}`)
		require.NoError(t, err)
		return recvFrame(t, g.a), ch
	}
	f, _ := send()
	lines := [][]byte{[]byte(f)}
	g.th.mu.Lock()
	expireOnceLocked(g.th, lines)
	g.th.mu.Unlock()
	assert.Equal(t, []string{"oryn_stop_expired"}, typesOf([]string{string(lines[0])}))
	assert.Equal(t, idOf(t, f), idOf(t, string(lines[0])), "命令计数与应答照旧对得上")

	f, ch := send()
	g.th.mu.Lock()
	g.s.requeueUnwrittenLocked(g.th, [][]byte{[]byte(f)})
	assert.Empty(t, g.th.queue)
	g.th.mu.Unlock()
	assert.Equal(t, CodeAgentUnavailable, respCode(t, ch))
	assert.Empty(t, sent(g.a))
}
