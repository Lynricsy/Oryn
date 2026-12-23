package threads_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// followUp 发一条消息，不论线程在不在回合里（同网页发送：带幂等键，未送达时能跨控制面重启保留）。
func (e *swapEnv) followUp(id, text string) {
	e.t.Helper()
	f, _ := json.Marshal(map[string]string{"type": "prompt", "message": text, "streamingBehavior": "followUp"})
	require.NoError(e.t, e.s.CommandKeyed(e.ctx, id, "key-"+text, f, nil))
}

// restartLinked 重启控制面：orb 的 link 随之断开重连，启动后续投没送达的消息（同 server 的启动顺序）。
func (e *swapEnv) restartLinked(orbID string) {
	e.t.Helper()
	e.s.Close()
	e.o.Rebind()
	require.NoError(e.t, e.o.Relink(orbID))
	e.start()
	e.s.ResumeSends()
}

// deliveredInOrder 断言每条消息都进了会话，各一次，且顺序与 texts 相同。
func (e *swapEnv) deliveredInOrder(id string, texts ...string) {
	e.t.Helper()
	for _, s := range texts {
		e.waitText(id, s)
	}
	e.waitIdle(id)
	time.Sleep(200 * time.Millisecond)
	last := int64(-1)
	for _, s := range texts {
		assert.Equal(e.t, 1, e.userMessages(id, s), "消息 %q 恰好一次", s)
		var seq int64
		require.NoError(e.t, e.st.DB.QueryRowContext(e.ctx, `SELECT MIN(seq) FROM entries WHERE thread_id = ? AND type = 'message'
			AND json_extract(payload, '$.message.role') = 'user' AND CAST(payload AS TEXT) LIKE ?`, id, "%"+s+"%").Scan(&seq))
		assert.Greater(e.t, seq, last, "消息 %q 的顺序", s)
		last = seq
	}
}

// 更换环境期间的消息与保存：换完后消息在新 orb 上按序各执行一次、保存的内容也在新 orb；换失败时两者都在原 orb。
// 期间控制面重启与否结论相同。
func TestSwapKeepsMessagesAndWrites(t *testing.T) {
	for _, fail := range []bool{false, true} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("fail=%v,restart=%v", fail, restart), func(t *testing.T) {
				e := newSwapEnv(t, nil)
				a := e.thread("")
				x := e.orbOf(a)
				before, err := e.begin(x, a)
				require.NoError(t, err)
				if fail {
					e.o.FailSnapshots(errors.New("no space"))
				}
				e.o.GateSnapshots(true)
				v := e.swap(x, "large")
				e.followUp(a, "msg-one")
				require.NoError(t, e.save(before, "before", "1"))
				e.snapshotting()
				e.followUp(a, "msg-two")
				if restart {
					e.o.OpenWrites(x, false) // 写入口只在内存里
					e.restartLinked(x)
				}
				e.followUp(a, "msg-three")
				ch := e.beginLater(x, a)
				e.stillWaiting(ch)
				e.o.GateSnapshots(false)

				op := e.waitFinished(v.ID)
				b := <-ch
				require.NoError(t, b.err)
				require.NoError(t, e.save(b.w, "during", "2"))
				if fail {
					require.Equal(t, threads.SwapStageFailed, op.Stage)
					assert.Equal(t, x, e.orbOf(a))
				} else {
					require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
					assert.Equal(t, *op.ToOrbID, e.orbOf(a))
				}
				assert.Equal(t, "1", e.saved(a, "before"))
				assert.Equal(t, "2", e.saved(a, "during"))
				e.followUp(a, "msg-four")
				e.deliveredInOrder(a, "msg-one", "msg-two", "msg-three", "msg-four")
			})
		}
	}
}

// 更换开始之前就已受理、还没送到 agent 的消息（orb 刚被唤醒、agent 还没启动完），连同控制面重启：换完后在新 orb 上、
// 换失败时在原 orb 上，按序各执行一次。
func TestSwapKeepsUndeliveredFromBefore(t *testing.T) {
	for _, fail := range []bool{false, true} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("fail=%v,restart=%v", fail, restart), func(t *testing.T) {
				e := newSwapEnv(t, nil)
				a := e.thread("")
				x := e.orbOf(a)
				require.NoError(t, e.o.Pause(e.ctx, x, orbs.PauseFreeze))
				require.Eventually(t, func() bool { return e.orb(x).State == orbs.StateFrozen }, 10*time.Second, 10*time.Millisecond)
				if fail {
					e.o.FailSnapshots(errors.New("no space"))
				}
				arrived, release := e.o.GateCall("agent.start")
				e.followUp(a, "msg-one")
				select {
				case <-arrived:
				case <-time.After(10 * time.Second):
					t.Fatal("没有启动 agent")
				}
				v := e.swap(x, "large")
				e.followUp(a, "msg-two")
				if restart {
					e.s.Close() // 先停控制面再放行：第一条一定还没写给 agent
					release()
					e.restartLinked(x)
				} else {
					release()
				}
				op := e.waitFinished(v.ID)
				if fail {
					require.Equal(t, threads.SwapStageFailed, op.Stage)
					assert.Equal(t, x, e.orbOf(a))
				} else {
					require.Equal(t, threads.SwapStageDone, op.Stage, "error: %v", op.Error)
					assert.Equal(t, *op.ToOrbID, e.orbOf(a))
				}
				e.followUp(a, "msg-three")
				e.deliveredInOrder(a, "msg-one", "msg-two", "msg-three")
			})
		}
	}
}

// endingOrbs 在更换失败已落库、暂持的消息还没放出时停住（收尾先开写入口，再放消息）。
type endingOrbs struct {
	*threadstest.Orbs
	reached, resume chan struct{}
}

func (o *endingOrbs) OpenWrites(orbID string, moved bool) {
	close(o.reached)
	<-o.resume
	o.Orbs.OpenWrites(orbID, moved)
}

// 更换失败已落库、暂持的消息还没放出时发来的消息：排在暂持的后面，各执行一次。
func TestSwapFailedNewMessageKeepsOrder(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	e.s.Close()
	e.o.Rebind()
	require.NoError(t, e.o.Relink(x))
	o := &endingOrbs{Orbs: e.o, reached: make(chan struct{}), resume: make(chan struct{})}
	e.s = threads.New(e.cfg, e.st, o)
	e.s.SetHandOver(e.ho)
	require.NoError(t, e.s.StartSwaps())
	t.Cleanup(e.s.Close)

	e.o.FailSnapshots(errors.New("no space"))
	e.o.GateSnapshots(true)
	e.swap(x, "large")
	e.snapshotting()
	e.followUp(a, "msg-one")
	e.o.GateSnapshots(false)
	<-o.reached
	e.followUp(a, "msg-two")
	close(o.resume)
	e.deliveredInOrder(a, "msg-one", "msg-two")
}

// 更换结束时暂持的消息没放出来（写库失败）：写库恢复后，下一条消息先带出它们，不用等控制面重启。
func TestSwapHeldReleasedByNextMessage(t *testing.T) {
	e := newSwapEnv(t, nil)
	a := e.thread("")
	x := e.orbOf(a)
	e.o.FailSnapshots(errors.New("no space"))
	e.o.GateSnapshots(true)
	v := e.swap(x, "large")
	e.snapshotting()
	e.followUp(a, "msg-one")
	_, err := e.st.DB.ExecContext(e.ctx, `CREATE TRIGGER no_release BEFORE UPDATE OF startup_frames ON threads BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	require.NoError(t, err)
	e.o.GateSnapshots(false)
	require.Equal(t, threads.SwapStageFailed, e.waitFinished(v.ID).Stage)
	f, _ := json.Marshal(map[string]string{"type": "prompt", "message": "refused"})
	require.Error(t, e.s.CommandKeyed(e.ctx, a, "key-refused", f, nil), "更早的消息放不出来时不受理新的，免得越过它们")
	_, err = e.st.DB.ExecContext(e.ctx, `DROP TRIGGER no_release`)
	require.NoError(t, err)
	e.followUp(a, "msg-two")
	e.deliveredInOrder(a, "msg-one", "msg-two")
	assert.Zero(t, e.userMessages(a, "refused"))
}

// lateOrbs 把 orb 事件按序扣住，直到 release 关闭（模拟事件积压：库里的状态已变，线程服务还不知道）。
type lateOrbs struct {
	*threadstest.Orbs
	release chan struct{}
}

func (o *lateOrbs) Subscribe(fn func(threads.OrbEvent)) {
	ch := make(chan threads.OrbEvent, 64)
	go func() {
		<-o.release
		for ev := range ch {
			fn(ev)
		}
	}()
	o.Orbs.Subscribe(func(ev threads.OrbEvent) { ch <- ev })
}

// orb 已冻结 / 停机、状态事件还没送到时发来的消息：照样唤醒并送达，不会一直排队。
func TestMessageBeforePauseEventWakes(t *testing.T) {
	for _, mode := range []string{orbs.PauseFreeze, orbs.PauseStop} {
		t.Run(mode, func(t *testing.T) {
			e := newSwapEnv(t, nil)
			a := e.thread("")
			x := e.orbOf(a)
			e.s.Close()
			e.o.Rebind()
			require.NoError(t, e.o.Relink(x))
			o := &lateOrbs{Orbs: e.o, release: make(chan struct{})}
			e.s = threads.New(e.cfg, e.st, o)
			e.s.SetHandOver(e.ho)
			require.NoError(t, e.s.StartSwaps())
			t.Cleanup(e.s.Close)
			e.followUp(a, "msg-first") // 送达之后，线程服务缓存的 orb 状态是 ready
			e.deliveredInOrder(a, "msg-first")

			require.NoError(t, e.o.Pause(e.ctx, x, mode))
			wakes := len(e.o.Wakes())
			e.followUp(a, "msg-late")
			require.Eventually(t, func() bool { return len(e.o.Wakes()) > wakes }, 10*time.Second, 10*time.Millisecond, "没有唤醒 orb")
			close(o.release)
			e.deliveredInOrder(a, "msg-late")
		})
	}
}
