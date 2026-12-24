package threads_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// texts 返回线程转录里含 part 的用户消息。
func (e *swapEnv) texts(id, part string) (n int) {
	e.t.Helper()
	require.NoError(e.t, e.st.DB.QueryRowContext(e.ctx,
		`SELECT COUNT(*) FROM entries WHERE thread_id = ? AND stale = 0 AND type = 'message'
		   AND json_extract(CAST(payload AS TEXT), '$.message.role') = 'user' AND instr(CAST(payload AS TEXT), ?) > 0`, id, part).Scan(&n))
	return n
}

func (e *swapEnv) resize(id string) db.OrbResize {
	e.t.Helper()
	r, err := e.st.Q.GetOrbResize(e.ctx, id)
	require.NoError(e.t, err)
	return r
}

// settled 发一条普通消息并等它处理完：在它之前送出的回执此时都已进转录。
func (e *swapEnv) settled(id string) {
	e.t.Helper()
	e.prompt(id, "对照消息")
	e.waitText(id, "对照消息")
	e.waitIdle(id)
}

// watchBlocked 返回的通道在热换停下等配置调整时有值；控制面重启后仍有效。
func (e *swapEnv) watchBlocked() <-chan struct{} {
	ch := make(chan struct{}, 1)
	e.waitsResize = func(string) {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	e.s.OnSwapWaitsResizeForTest(e.waitsResize)
	return ch
}

// waitBlocked 等热换停下等配置调整；它没有等、直接换完了就报错并继续，让后面的核对说明错在哪里。
func (e *swapEnv) waitBlocked(opID string, waiting <-chan struct{}) {
	e.t.Helper()
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-waiting:
			return
		case <-tick.C:
			if e.op(opID).FinishedAt != nil {
				e.t.Error("调整还没有结果，环境已经换完")
				return
			}
		}
	}
}

// 环境换完之后，旧卡片（另一台设备、还没收到推送的页面）上的操作不能再作用到换下的那台。
func TestResizeStaleCardAfterSwap(t *testing.T) {
	for name, tc := range map[string]struct {
		live, approve, applied bool
	}{
		"批准，就地生效": {live: true, approve: true},
		"批准，转为热换": {approve: true},
		"拒绝":      {live: true},
		"现在恢复":    {live: true, applied: true},
	} {
		t.Run(name, func(t *testing.T) {
			e, th, orb := newResizeEnv(t, tc.live)
			var calls atomic.Int32
			r := e.request(orb, th, "large")
			if tc.applied {
				e.approve(orb, r.ID)
				e.waitText(th, "这台 orb 已换成 large，")
				e.waitIdle(th)
			}
			before := e.orb(orb).Type
			e.o.OnResize(func(string, string) error { calls.Add(1); return nil })
			require.Equal(t, threads.SwapStageDone, e.waitFinished(e.swap(orb, "xlarge").ID).Stage)
			now := e.orbOf(th)
			require.NotEqual(t, orb, now)

			for range 2 { // 两台设备各点一次，得到同样的说明
				var err error
				if tc.applied {
					_, err = e.s.RestoreResize(e.ctx, orb, r.ID)
				} else {
					_, err = e.s.DecideResize(e.ctx, orb, r.ID, tc.approve)
				}
				assert.Equal(t, threads.CodeResizeOrbReplaced, errCodeOf(err))
			}
			e.settled(th)
			assert.Zero(t, calls.Load(), "没有碰任何一台 orb")
			assert.Equal(t, before, e.orb(orb).Type)
			assert.Equal(t, "xlarge", e.orb(now).Type)
			assert.Equal(t, now, e.orbOf(th), "没有再换一次")
			assert.Equal(t, string(apigen.OrbResizeCancelled), e.resize(r.ID).State)
			assert.Zero(t, e.texts(th, "主人没有同意"))
			if !tc.applied {
				assert.Zero(t, e.texts(th, "已换成"))
			}
			assert.Equal(t, map[bool]int{true: 1, false: 0}[tc.approve], e.texts(th, "没有生效"), "批准落空时说一次")
		})
	}
}

// 正在换环境时批准：拒绝并留着申请；换完再点是旧卡片。
func TestResizeApproveDuringSwap(t *testing.T) {
	e, th, orb := newResizeEnv(t, true)
	r := e.request(orb, th, "large")
	arrived, release := e.o.GateCall("swap.probe")
	op := e.swap(orb, "xlarge")
	<-arrived
	_, err := e.s.DecideResize(e.ctx, orb, r.ID, true)
	assert.Equal(t, threads.CodeOrbSwapping, errCodeOf(err))
	assert.Equal(t, string(apigen.OrbResizePending), e.resize(r.ID).State)
	release()
	require.Equal(t, threads.SwapStageDone, e.waitFinished(op.ID).Stage)
	_, err = e.s.DecideResize(e.ctx, orb, r.ID, true)
	assert.Equal(t, threads.CodeResizeOrbReplaced, errCodeOf(err))
	assert.Equal(t, "medium", e.orb(orb).Type)
}

// 两台设备同时处理转为热换的申请：另一台的「拒绝」恰好落在批准读过申请、热换登记之前。只能有一个算数。
func TestResizeDeclineBeatsApproveOfSwap(t *testing.T) {
	e, th, orb := newResizeEnv(t, false)
	r := e.request(orb, th, "large")
	_, err := e.st.DB.ExecContext(e.ctx, `CREATE TRIGGER other_device BEFORE INSERT ON swap_ops BEGIN
		UPDATE orb_resizes SET state = 'declined' WHERE state = 'pending'; END`)
	require.NoError(t, err)
	_, err = e.s.DecideResize(e.ctx, orb, r.ID, true)
	require.NoError(t, err)
	assert.Equal(t, string(apigen.OrbResizeSwapped), e.resize(r.ID).State, "换了环境的申请不能同时记成已拒绝")
}

// 两台设备同时点「批准」与「拒绝」：执行的与记下的一致。
func TestResizeTwoDevicesDecideAtOnce(t *testing.T) {
	for name, live := range map[string]bool{"就地生效": true, "转为热换": false} {
		t.Run(name, func(t *testing.T) {
			e, th, orb := newResizeEnv(t, live)
			var calls atomic.Int32
			e.o.OnResize(func(string, string) error { calls.Add(1); return nil })
			for range 10 {
				r := e.request(orb, th, "large")
				var wg sync.WaitGroup
				errs := make([]error, 2)
				for i, approve := range []bool{true, false} {
					wg.Go(func() { _, errs[i] = e.s.DecideResize(e.ctx, orb, r.ID, approve) })
				}
				wg.Wait()
				require.True(t, (errs[0] == nil) != (errs[1] == nil), "恰好一个算数：%v", errs)
				if errs[0] == nil {
					return // 批准赢了；环境或配置已变，后面的轮次没有意义
				}
				var ops int
				require.NoError(t, e.st.DB.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM swap_ops`).Scan(&ops))
				assert.Zero(t, ops)
				assert.Zero(t, calls.Load())
				assert.Equal(t, string(apigen.OrbResizeDeclined), e.resize(r.ID).State)
			}
		})
	}
}

// 批准已经提交、调整还没有结果时主人换环境：调整先做完，再换环境。三处停住各换一次，控制面重启也一样。
// 两台 orb 的实际配置、申请的最终状态与 agent 收到的回执要一致。
func TestSwapWaitsForApprovedResize(t *testing.T) {
	const accepted, running, unrecorded = "批准已提交、未执行", "provider 执行中", "已执行、未记结果"
	for _, at := range []string{accepted, running, unrecorded} {
		for _, restart := range []bool{false, true} {
			t.Run(at+map[bool]string{true: "/控制面重启"}[restart], func(t *testing.T) {
				e, th, orb := newResizeEnv(t, true)
				waiting := e.watchBlocked()
				r := e.request(orb, th, "large")
				arrived, resume := make(chan struct{}), make(chan struct{})
				var once sync.Once
				var late atomic.Bool
				e.o.OnResize(func(id, typ string) (err error) {
					assert.Equal(t, orb, id)
					once.Do(func() {
						if at == accepted {
							return
						}
						if at == unrecorded {
							require.NoError(t, e.st.Q.SetOrbSpec(e.ctx, db.SetOrbSpecParams{Type: typ, Cpus: 1, MemoryMb: 1024, ID: id}))
						}
						close(arrived)
						if restart {
							err = context.Canceled // 等结果的一方没了，结果不明
						} else {
							<-resume
						}
					})
					if len(e.o.Snapshots()) > 0 {
						late.Store(true)
					}
					return err
				})
				release := func() { close(resume) }
				if at == accepted {
					release = e.s.HoldResizeForTest(r.ID)
				}
				_, err := e.s.DecideResize(e.ctx, orb, r.ID, true)
				require.NoError(t, err)
				if at != accepted {
					<-arrived
				}

				op := e.swap(orb, "xlarge")
				e.waitBlocked(op.ID, waiting)
				assert.Equal(t, string(apigen.OrbResizeApplying), e.resize(r.ID).State)
				if restart {
					e.restart()
				} else {
					release()
				}

				require.Equal(t, threads.SwapStageDone, e.waitFinished(op.ID).Stage)
				now := e.orbOf(th)
				require.NotEqual(t, orb, now)
				e.waitText(th, "换环境之前")
				e.settled(th)
				e.s.SweepResizes(e.ctx)
				assert.False(t, late.Load(), "拍快照之后不再调整旧环境")
				assert.Equal(t, "large", e.orb(orb).Type)
				assert.Equal(t, "xlarge", e.orb(now).Type)
				got := e.resize(r.ID)
				assert.Equal(t, string(apigen.OrbResizeCancelled), got.State, "随旧环境结束，不再恢复")
				assert.NotNil(t, got.AppliedAt, "确实生效过")
				assert.Equal(t, 1, e.texts(th, "换环境之前"))
				assert.Zero(t, e.texts(th, "这台 orb 已换成"), "读到它时已经在新环境里")
			})
		}
	}
}

// 等调整的时候主人取消了更换：调整照常生效，回执不能说它作废了。
func TestResizeStandsWhenSwapIsCancelled(t *testing.T) {
	e, th, orb := newResizeEnv(t, true)
	waiting := e.watchBlocked()
	r := e.request(orb, th, "large")
	arrived, resume := make(chan struct{}), make(chan struct{})
	e.o.OnResize(func(string, string) error { close(arrived); <-resume; return nil })
	_, err := e.s.DecideResize(e.ctx, orb, r.ID, true)
	require.NoError(t, err)
	<-arrived
	op := e.swap(orb, "xlarge")
	e.waitBlocked(op.ID, waiting)
	_, err = e.s.CancelSwap(e.ctx, orb)
	require.NoError(t, err)
	close(resume)
	e.waitResize(r.ID, apigen.OrbResizeApplied)
	e.waitText(th, "这台 orb 已换成 large，")
	assert.Equal(t, orb, e.orbOf(th))
	assert.Equal(t, "large", e.orb(orb).Type)
}

// 调整失败时换环境照常进行，回执说没有换成。
func TestSwapProceedsWhenResizeFails(t *testing.T) {
	e, th, orb := newResizeEnv(t, true)
	waiting := e.watchBlocked()
	r := e.request(orb, th, "large")
	arrived, resume := make(chan struct{}), make(chan struct{})
	e.o.OnResize(func(string, string) error {
		close(arrived)
		<-resume
		return &orbs.ResizeError{Detail: "宿主机不够"}
	})
	_, err := e.s.DecideResize(e.ctx, orb, r.ID, true)
	require.NoError(t, err)
	<-arrived
	op := e.swap(orb, "xlarge")
	e.waitBlocked(op.ID, waiting)
	close(resume)
	require.Equal(t, threads.SwapStageDone, e.waitFinished(op.ID).Stage)
	e.waitText(th, "没有换成")
	assert.Equal(t, "medium", e.orb(orb).Type)
	assert.Equal(t, string(apigen.OrbResizeFailed), e.resize(r.ID).State)
}

// 调整一直没有结果（provider 掉线）：换环境不会一直等，到时失败，线程留在原来的环境，调整有结果后照常收尾。
func TestSwapGivesUpWaitingForResize(t *testing.T) {
	e, th, orb := newResizeEnv(t, true)
	waiting := e.watchBlocked()
	r := e.request(orb, th, "large")
	e.o.OnResize(func(string, string) error { return context.DeadlineExceeded })
	_, err := e.s.DecideResize(e.ctx, orb, r.ID, true)
	require.NoError(t, err)
	op := e.swap(orb, "xlarge")
	e.waitBlocked(op.ID, waiting)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE swap_ops SET created_at = created_at - ? WHERE id = ?`, (17 * time.Minute).Milliseconds(), op.ID)
	require.NoError(t, err)
	e.restartLinked(orb) // 受理时间在开始等待时读一次，重启后按库里的算
	got := e.waitFinished(op.ID)
	assert.Equal(t, threads.SwapStageFailed, got.Stage)
	require.NotNil(t, got.Error)
	assert.Contains(t, *got.Error, "size change")
	assert.Equal(t, orb, e.orbOf(th))
	assert.Equal(t, string(apigen.OrbResizeApplying), e.resize(r.ID).State)

	e.o.OnResize(nil)
	e.s.SweepResizes(e.ctx)
	e.waitResize(r.ID, apigen.OrbResizeApplied)
	e.waitText(th, "这台 orb 已换成 large，")
	assert.Equal(t, "large", e.orb(orb).Type)
}

// 恢复原配置与批准走同一段执行：正在恢复时换环境要等它；已经在换环境时不再开始恢复。
func TestSwapAndRestoreExcludeEachOther(t *testing.T) {
	applied := func(t *testing.T) (e *swapEnv, th, orb, id string, waiting <-chan struct{}) {
		e, th, orb = newResizeEnv(t, true)
		waiting = e.watchBlocked()
		r := e.request(orb, th, "large")
		e.approve(orb, r.ID)
		e.waitText(th, "这台 orb 已换成 large，")
		e.waitIdle(th)
		return e, th, orb, r.ID, waiting
	}
	t.Run("恢复执行中", func(t *testing.T) {
		e, th, orb, id, waiting := applied(t)
		arrived, resume := make(chan struct{}), make(chan struct{})
		e.o.OnResize(func(string, string) error {
			close(arrived)
			<-resume
			assert.Empty(t, e.o.Snapshots())
			return nil
		})
		res := make(chan error, 1)
		go func() { _, err := e.s.RestoreResize(e.ctx, orb, id); res <- err }()
		<-arrived
		op := e.swap(orb, "xlarge")
		e.waitBlocked(op.ID, waiting)
		close(resume)
		require.NoError(t, <-res)
		require.Equal(t, threads.SwapStageDone, e.waitFinished(op.ID).Stage)
		assert.Equal(t, "medium", e.orb(orb).Type)
		assert.Equal(t, "xlarge", e.orb(e.orbOf(th)).Type)
		assert.Equal(t, string(apigen.OrbResizeRestored), e.resize(id).State)
	})
	t.Run("恢复交给 provider 后控制面重启", func(t *testing.T) {
		e, th, orb, id, waiting := applied(t)
		_, err := e.st.DB.ExecContext(e.ctx, `INSERT INTO jobs (id, provider_id, orb_id, op, params, state, created_at)
			SELECT 'job-restore', provider_id, id, 'resize', '{"type":"medium"}', 'claimed', ? FROM orbs WHERE id = ?`, time.Now().UnixMilli(), orb)
		require.NoError(t, err)
		e.restart()
		op := e.swap(orb, "xlarge")
		e.waitBlocked(op.ID, waiting)
		assert.Empty(t, e.o.Snapshots())
		_, err = e.st.DB.ExecContext(e.ctx, `UPDATE orbs SET type = 'medium' WHERE id = ?`, orb)
		require.NoError(t, err)
		_, err = e.st.DB.ExecContext(e.ctx, `UPDATE jobs SET state = 'succeeded' WHERE id = 'job-restore'`)
		require.NoError(t, err)
		require.Equal(t, threads.SwapStageDone, e.waitFinished(op.ID).Stage)
		e.s.SweepResizes(e.ctx)
		assert.Equal(t, "medium", e.orb(orb).Type)
		assert.Equal(t, "xlarge", e.orb(e.orbOf(th)).Type)
		assert.Equal(t, string(apigen.OrbResizeRestored), e.resize(id).State)
	})
	t.Run("已经在换环境", func(t *testing.T) {
		e, th, orb, id, _ := applied(t)
		var calls atomic.Int32
		e.o.OnResize(func(string, string) error { calls.Add(1); return nil })
		time.Sleep(2 * time.Millisecond)
		e.o.SetState(orb, orbs.StateFrozen) // 自动恢复的条件也满足了
		arrived, release := e.o.GateCall("swap.probe")
		op := e.swap(orb, "xlarge")
		<-arrived
		_, err := e.s.RestoreResize(e.ctx, orb, id)
		assert.Equal(t, threads.CodeOrbSwapping, errCodeOf(err))
		e.s.SweepResizes(e.ctx)
		release()
		require.Equal(t, threads.SwapStageDone, e.waitFinished(op.ID).Stage)
		e.s.SweepResizes(e.ctx)
		assert.Zero(t, calls.Load())
		assert.Equal(t, "large", e.orb(orb).Type)
		assert.Equal(t, "xlarge", e.orb(e.orbOf(th)).Type)
		assert.Equal(t, string(apigen.OrbResizeCancelled), e.resize(id).State)
	})
}
