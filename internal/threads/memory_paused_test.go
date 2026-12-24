package threads

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// pausedMemory 是本来启用着、因版本暂停的记忆。
type pausedMemory struct{ suspended bool }

func (m pausedMemory) Suspended(context.Context) bool { return m.suspended }
func (pausedMemory) AgentMemory(context.Context, string, *string) (*apigen.LinkCtlAgentMemory, error) {
	return nil, nil
}

// 记忆暂停后接上升级前就在跑的 agent：静止的先停掉，排着的消息由新进程执行，一条不丢；正在跑的不打断，静止后再停；
// 按新设置起的进程不重复停。
func TestPausedMemoryRestartsOldAgent(t *testing.T) {
	status := func(f *fixture, th *thread, st string) {
		raw, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: apigen.LinkCtlAgentStatusParamsStatus(st)})
		f.s.onAgentStatus(f.ctx, th.orbID, raw)
	}
	// next 取下一条 typ 类型的命令，途中出现 prompt 而 typ 不是它时失败
	next := func(t *testing.T, a *agentConn, typ string) string {
		t.Helper()
		for {
			select {
			case frame := <-a.out:
				got, _, _ := frameHeader(frame)
				if got == typ {
					return string(frame)
				}
				require.NotEqual(t, "prompt", got, "旧 agent 不该收到消息")
			case <-time.After(3 * time.Second):
				t.Fatal("没有等到 " + typ)
			}
		}
	}
	setup := func(t *testing.T, suspended bool) (*fixture, *ctlOrbs, *thread, *agentConn) {
		f := newFixture(t, Config{Memory: pausedMemory{suspended}})
		o := newCtlOrbs(t, f.orbs)
		f.s.orbs = o
		th := f.thread(f.orb("ready"), StateIdle)
		a := fakeAgent(16)
		attach(th, a, apigen.AgentStatusStarting)
		th.mu.Lock()
		th.settled, th.unsynced = false, true // 控制面刚重启，不知道它静不静止
		th.mu.Unlock()
		return f, o, th, a
	}
	queued := func(f *fixture, th *thread) {
		_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "升级后的消息"}, nil)
		require.NoError(t, err)
	}

	// stopped 等 agent.stop；投递消息会先触发一次幂等的 agent.start
	stopped := func(t *testing.T, o *ctlOrbs) {
		t.Helper()
		for m := ""; m != "agent.stop"; {
			m = o.nextCall(t).method
		}
	}

	t.Run("静止的先重启再执行", func(t *testing.T) {
		f, o, th, a := setup(t, true)
		queued(f, th)
		status(f, th, "ready")
		f.respond(th, next(t, a, "get_state"), true, `{"isStreaming":false,"isSettled":true}`)
		stopped(t, o)
		status(f, th, "exited")
		require.Eventually(t, func() bool { th.mu.Lock(); defer th.mu.Unlock(); return !th.stopping }, 3*time.Second, time.Millisecond)
		f.s.startAgent(f.ctx, th.id)
		status(f, th, "starting")
		b := fakeAgent(16)
		attach(th, b, apigen.AgentStatusStarting)
		status(f, th, "ready")
		assert.Contains(t, next(t, b, "prompt"), "升级后的消息")
		for len(a.out) > 0 {
			assert.NotContains(t, string(<-a.out), "升级后的消息")
		}
	})
	t.Run("问状态时断线，接回来重新问", func(t *testing.T) {
		f, o, th, a := setup(t, true)
		queued(f, th)
		status(f, th, "ready")
		next(t, a, "get_state")
		b := fakeAgent(16)
		attach(th, b, apigen.AgentStatusReady)
		status(f, th, "ready")
		f.respond(th, next(t, b, "get_state"), true, `{"isStreaming":false,"isSettled":true}`)
		stopped(t, o)
		for len(b.out) > 0 {
			assert.NotContains(t, string(<-b.out), "升级后的消息")
		}
	})
	t.Run("正在跑的不打断", func(t *testing.T) {
		f, o, th, a := setup(t, true)
		status(f, th, "ready")
		f.respond(th, next(t, a, "get_state"), true, `{"isStreaming":true,"isSettled":false}`)
		o.mu.Lock()
		assert.Empty(t, o.calls)
		o.mu.Unlock()
		f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"session_settled"}`))
		stopped(t, o)
	})
	t.Run("没启用过记忆的不动", func(t *testing.T) {
		f, o, th, a := setup(t, false)
		queued(f, th)
		status(f, th, "ready")
		assert.Contains(t, next(t, a, "prompt"), "升级后的消息")
		o.mu.Lock()
		defer o.mu.Unlock()
		for _, c := range o.calls {
			assert.NotEqual(t, "agent.stop", c.method)
		}
	})
}
