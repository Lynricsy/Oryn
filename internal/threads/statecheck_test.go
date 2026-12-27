package threads

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/link"
)

const (
	coreBusy = `{"isStreaming":true,"isSettled":false}`
	coreRest = `{"isStreaming":false,"isSettled":true}`
	coreWait = `{"isStreaming":false,"isSettled":false}`
)

// midTool 让线程停在一个还没结束的工具调用里。
func midTool(t *testing.T) (*fixture, *thread, *agentConn, *recObserver) {
	t.Helper()
	f := newFixture(t, Config{})
	th, a, o := readyThread(f)
	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, `{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash"}`)
	require.Equal(t, StateWorking, f.state(th))
	sent(a)
	return f, th, a, o
}

func (f *fixture) state(th *thread) string {
	th.mu.Lock()
	defer th.mu.Unlock()
	return th.state
}

// finishTurn 让在跑的回合正常结束。
func (f *fixture) finishTurn(th *thread) {
	f.frame(th, `{"type":"agent_end","messages":[],"isTerminal":true,"yielded":true}`)
	f.frame(th, `{"type":"session_settled"}`)
}

// checkTwice 核对两遍，以 state 答复它发出的查询；返回有没有问。
func (f *fixture) checkTwice(th *thread, a *agentConn, state string) bool {
	f.t.Helper()
	f.s.checkStates()
	require.Empty(f.t, frameOf(sent(a), `"get_state"`), "第一次看到疑点不问")
	f.s.checkStates()
	ask := frameOf(sent(a), `"get_state"`)
	if ask == "" {
		return false
	}
	f.respond(th, ask, true, state)
	return true
}

// 回合进行中，又一条消息被本地处理（/context 之类）或被拒：在跑的回合不受影响，线程不能变成空闲，也不能报完成。
func TestRefusedMessageKeepsRunningTurn(t *testing.T) {
	for name, c := range map[string]struct {
		frame string
		ok    bool
		data  string
	}{
		"本地命令":       {`{"type":"prompt","message":"/context","streamingBehavior":"steer"}`, true, `{"agentInvoked":false}`},
		"排队的本地命令":    {`{"type":"prompt","message":"/usage","streamingBehavior":"followUp"}`, true, `{"agentInvoked":false}`},
		"被拒的消息":      {`{"type":"prompt","message":"hi","streamingBehavior":"steer"}`, false, ""},
		"被拒的 resume": {`{"type":"resume"}`, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f, th, a, o := midTool(t)
			require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(c.frame), nil))
			f.respond(th, lastCommand(t, sent(a)), c.ok, c.data)
			assert.Equal(t, StateWorking, f.state(th))
			assert.False(t, f.s.TryQuiesceIdle(th.orbID, func() bool { return true }), "在跑的环境不能冻结")
			for _, ev := range o.snapshot().states {
				assert.NotEqual(t, StateIdle, ev.State, "没有提前报完成")
			}

			f.finishTurn(th)
			assert.Equal(t, StateIdle, f.state(th), "正常结束仍变空闲")
		})
	}
}

// lastCommand 是最后一条不是 get_state 的命令。
func lastCommand(t *testing.T, frames []string) string {
	t.Helper()
	for i := len(frames) - 1; i >= 0; i-- {
		if typ, _, _ := frameHeader(json.RawMessage(frames[i])); typ != "get_state" {
			return frames[i]
		}
	}
	t.Fatal("没有写出命令")
	return ""
}

// 长工具调用中断线、丢了帧：以 get_state 为准之前仍算在跑，不闪成空闲（那会当作回合结束发出完成通知）。
func TestFramesLostMidTurnStaysWorking(t *testing.T) {
	for name, c := range map[string]struct{ state, want string }{
		"还在跑":     {coreBusy, StateWorking},
		"断线期间结束了": {coreRest, StateIdle},
	} {
		t.Run(name, func(t *testing.T) {
			f, th, a, o := midTool(t)
			before := len(o.snapshot().states)
			f.s.onFramesLost(f.ctx, th)
			assert.Equal(t, StateWorking, f.state(th))
			assert.Len(t, o.snapshot().states, before, "没有状态变化")
			f.respond(th, frameOf(sent(a), `"get_state"`), true, c.state)
			assert.Equal(t, c.want, f.state(th))
		})
	}
}

// 控制面重启后，环境补来的一小段旧帧里有上一个回合的结束：不能当成现在这个回合结束了。
func TestReplayedEndAfterRestartStaysWorking(t *testing.T) {
	for name, c := range map[string]struct{ state, want string }{
		"还在跑":   {coreBusy, StateWorking},
		"真的结束了": {coreRest, StateIdle},
	} {
		t.Run(name, func(t *testing.T) {
			f, th, _, _ := midTool(t)
			f, a := restartOn(t, f, th.id, "bootA.1")
			th, err := f.s.get(f.ctx, th.id)
			require.NoError(t, err)
			o := &recObserver{}
			f.s.AddObserver(o)
			f.finishTurn(th)
			f.frame(th, `{"type":"prompt_result","id":"old","agentInvoked":true,"status":"error"}`)
			assert.Equal(t, StateWorking, f.state(th))
			assert.Empty(t, o.snapshot().states, "没有提前报完成或出错")
			f.frame(th, `{"type":"agent_start"}`)
			f.respond(th, frameOf(sent(a), `"get_state"`), true, c.state)
			assert.Equal(t, c.want, f.state(th))
		})
	}
}

// 控制面与 agent 对不上时自己对齐。
func TestStateCheckAligns(t *testing.T) {
	// wrong 模拟漏掉帧之后留下的错误标志
	wrong := func(f *fixture, th *thread, working, settled bool) {
		th.mu.Lock()
		th.live.SetWorking(working)
		th.settled = settled
		f.s.recompute(f.ctx, th)
		th.mu.Unlock()
	}
	quiet := func(th *thread) { th.lastFrameAt.Store(time.Now().Add(-2 * stateCheckQuiet).UnixMilli()) }

	t.Run("在跑却显示空闲", func(t *testing.T) {
		f, th, a, _ := midTool(t)
		wrong(f, th, false, false)
		require.Equal(t, StateIdle, f.state(th))
		require.True(t, f.checkTwice(th, a, coreBusy))
		assert.Equal(t, StateWorking, f.state(th))
		f.finishTurn(th)
		assert.Equal(t, StateIdle, f.state(th))
	})
	t.Run("在跑却显示空闲且静止", func(t *testing.T) {
		f, th, a, _ := midTool(t)
		wrong(f, th, false, true)
		assert.False(t, f.checkTwice(th, a, coreBusy), "没有迹象时不问")
		f.frame(th, `{"type":"tool_execution_start","toolCallId":"c2","toolName":"bash"}`)
		require.True(t, f.checkTwice(th, a, coreBusy))
		assert.Equal(t, StateWorking, f.state(th))
		assert.False(t, f.s.TryQuiesceIdle(th.orbID, func() bool { return true }))
	})
	t.Run("早已静止却显示运行中", func(t *testing.T) {
		f, th, a, _ := midTool(t)
		assert.False(t, f.checkTwice(th, a, coreRest), "刚有过帧时不问")
		quiet(th)
		require.True(t, f.checkTwice(th, a, coreRest))
		assert.Equal(t, StateIdle, f.state(th))
		assert.True(t, f.s.TryQuiesceIdle(th.orbID, func() bool { return true }))
	})
	t.Run("长工具没有输出", func(t *testing.T) {
		f, th, a, _ := midTool(t)
		quiet(th)
		require.True(t, f.checkTwice(th, a, coreBusy))
		assert.Equal(t, StateWorking, f.state(th))
	})
	t.Run("自动核对不算有进展", func(t *testing.T) {
		f, th, a, _ := midTool(t)
		quiet(th)
		before := th.lastFrameAt.Load()
		require.True(t, f.checkTwice(th, a, coreBusy))
		assert.Equal(t, before, th.lastFrameAt.Load(), "看门狗据此判断卡死，核对不能替它续命")
		assert.False(t, f.checkTwice(th, a, coreBusy), "刚问过，不接着问")
		f.frame(th, `{"type":"tool_execution_update","toolCallId":"c1"}`)
		assert.Greater(t, th.lastFrameAt.Load(), before)
	})
	t.Run("重试期间开始了新回合", func(t *testing.T) {
		f, th, a, _ := midTool(t)
		f.s.onFramesLost(f.ctx, th)
		f.respondErr(th, frameOf(sent(a), `"get_state"`), "boom")
		f.s.checkStates()
		f.s.checkStates()
		stale := frameOf(sent(a), `"get_state"`)
		require.NotEmpty(t, stale)
		f.frame(th, `{"type":"agent_start"}`)
		f.respond(th, stale, true, coreRest)
		assert.Equal(t, StateWorking, f.state(th), "答的是上一个回合的状态")
		require.True(t, f.checkTwice(th, a, coreBusy), "再问一次")
		f.finishTurn(th)
		assert.Equal(t, StateIdle, f.state(th))
	})
	t.Run("重新同步的查询没得到答复", func(t *testing.T) {
		f, th, a, _ := midTool(t)
		f.s.onFramesLost(f.ctx, th)
		f.respondErr(th, frameOf(sent(a), `"get_state"`), "boom")
		require.True(t, f.checkTwice(th, a, coreRest))
		assert.Equal(t, StateIdle, f.state(th))
	})
}

// 核对不能帮倒忙：静止的线程不问；没有不一致的只问一次；问的期间换过回合的答复不作数。
func TestStateCheckLeavesAgreementAlone(t *testing.T) {
	t.Run("静止的不问", func(t *testing.T) {
		f, th, a, _ := midTool(t)
		f.finishTurn(th)
		f.respond(th, frameOf(sent(a), `"get_state"`), true, coreRest)
		assert.False(t, f.checkTwice(th, a, coreRest))
	})
	t.Run("排好的下一轮还没开始", func(t *testing.T) {
		f, th, a, _ := midTool(t)
		f.frame(th, `{"type":"agent_end","messages":[],"isTerminal":true,"yielded":true}`)
		f.respond(th, frameOf(sent(a), `"get_state"`), true, coreWait)
		require.True(t, f.checkTwice(th, a, coreWait))
		assert.Equal(t, StateIdle, f.state(th))
		assert.False(t, f.checkTwice(th, a, coreWait), "同一段里不再问")
	})
	for name, late := range map[string]struct{ before, after, state string }{
		"答复之前回合结束了": {`{"type":"tool_execution_start","toolCallId":"c2","toolName":"bash"}`, `{"type":"session_settled"}`, coreBusy},
		"答复之前又开始了":  {`{"type":"tool_execution_start","toolCallId":"c2","toolName":"bash"}`, `{"type":"agent_start"}`, coreRest},
	} {
		t.Run(name, func(t *testing.T) {
			f, th, a, _ := midTool(t)
			f.finishTurn(th)
			f.respond(th, frameOf(sent(a), `"get_state"`), true, coreRest)
			f.frame(th, late.before)
			f.s.checkStates()
			f.s.checkStates()
			ask := frameOf(sent(a), `"get_state"`)
			require.NotEmpty(t, ask)
			f.frame(th, late.after)
			want := f.state(th)
			f.respond(th, ask, true, late.state)
			assert.Equal(t, want, f.state(th))
		})
	}
}

// 流没断、中途声明丢了帧：在途的状态查询可能永远等不到应答，不能一直占着，挡住核对与冻结。
func TestStateQueryLostMidStream(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, _ := readyThread(f)
	c1, c2 := net.Pipe()
	cp, err := link.NewConnSession(c1, false)
	require.NoError(t, err)
	orbd, err := link.NewConnSession(c2, true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cp.Close(); _ = orbd.Close() })
	th.mu.Lock()
	th.agent, th.settled = nil, false
	th.mu.Unlock()
	go func() {
		if st, err := cp.AcceptStream(context.Background()); err == nil {
			f.s.onAgentStream(f.ctx, th.orbID, st.Header, st)
		}
	}()
	st, err := orbd.Open(f.ctx, link.StreamHeader{T: link.StreamAgent, ThreadID: th.id, Proc: "b.1"})
	require.NoError(t, err)
	asks, others := make(chan string, 16), make(chan string, 16)
	go func() {
		for {
			line, err := st.ReadLine(1 << 20)
			if err != nil {
				return
			}
			if typ, id, _ := frameHeader(json.RawMessage(line)); typ == "get_state" {
				asks <- id
			} else if id != "" {
				others <- fmt.Sprintf(`{"type":"response","id":%q,"command":%q,"success":true}`, id, typ)
			}
		}
	}()
	write := func(line string) {
		_, err := st.Write([]byte(line + "\n"))
		require.NoError(t, err)
	}
	ask := func() string {
		select {
		case id := <-asks:
			return id
		case <-time.After(10 * time.Second):
			t.Fatal("没有等到查询")
			return ""
		}
	}
	write(`{"type":"oryn_link_start","seq":1,"lost":false}`)
	lost := ask()
	write(`{"type":"oryn_link_start","seq":9,"lost":true}`)
	again := ask()
	require.NotEqual(t, lost, again)
	write(fmt.Sprintf(`{"type":"response","id":%q,"command":"get_state","success":true,"data":%s}`, again, coreRest))
	for len(others) > 0 {
		write(<-others)
	}
	require.Eventually(t, func() bool { return f.s.TryQuiesceIdle(th.orbID, func() bool { return true }) }, 10*time.Second, 5*time.Millisecond)
}
