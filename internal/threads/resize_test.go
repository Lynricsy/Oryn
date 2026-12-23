package threads_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// newResizeEnv：orb 起始为 medium；live 时 provider 支持就地调整。
func newResizeEnv(t *testing.T, live bool) (e *swapEnv, thread, orb string) {
	t.Helper()
	e = newSwapEnv(t, nil)
	caps := `{"freeze":true,"snapshot":true}`
	if live {
		caps = `{"freeze":true,"snapshot":true,"resize":true}`
	}
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE providers SET capabilities = ?, orb_types = ?`, caps,
		`[{"name":"medium","cpus":4,"memoryMB":8192},{"name":"large","cpus":8,"memoryMB":16384},{"name":"xlarge","cpus":16,"memoryMB":32768},{"name":"free","cpus":0,"memoryMB":0}]`)
	require.NoError(t, err)
	thread = e.thread("")
	return e, thread, e.orbOf(thread)
}

func (e *swapEnv) request(orb, thread, typ string) apigen.OrbResize {
	e.t.Helper()
	r, err := e.s.RequestResize(e.ctx, orb, thread, typ, "要跑全量测试")
	require.NoError(e.t, err)
	assert.Equal(e.t, apigen.OrbResizePending, r.State)
	return r
}

func (e *swapEnv) resizeRow(id string) (state, from string) {
	e.t.Helper()
	r, err := e.st.Q.GetOrbResize(e.ctx, id)
	require.NoError(e.t, err)
	return r.State, r.FromType
}

func (e *swapEnv) waitResize(id string, want apigen.OrbResizeState) {
	e.t.Helper()
	require.Eventually(e.t, func() bool { s, _ := e.resizeRow(id); return s == string(want) }, 10*time.Second, 5*time.Millisecond, "应到 %s", want)
}

// approve 批准并等它就地生效。
func (e *swapEnv) approve(orb, id string) {
	e.t.Helper()
	_, err := e.s.DecideResize(e.ctx, orb, id, true)
	require.NoError(e.t, err)
	e.waitResize(id, apigen.OrbResizeApplied)
}

// freeze 让 orb 在扩容之后冻结（state_changed_at 晚于 applied_at）。
func (e *swapEnv) freeze(orb string) {
	e.t.Helper()
	time.Sleep(2 * time.Millisecond)
	e.o.SetState(orb, orbs.StateFrozen)
}

func TestResizeApprovedThenRestoredOnceTheOrbIsFrozen(t *testing.T) {
	e, th, orb := newResizeEnv(t, true)
	notified := make(chan [2]string, 1)
	e.s.SetResizeNotify(func(_ context.Context, id, body string) { notified <- [2]string{id, body} })
	r := e.request(orb, th, "large")
	assert.Equal(t, apigen.OrbResizeLive, r.Mode)
	n := <-notified
	assert.Equal(t, th, n[0])
	assert.Contains(t, n[1], "要跑全量测试")
	assert.Equal(t, "medium", e.orb(orb).Type, "批准之前什么都不变")
	st, err := e.s.SwapStates(e.ctx, orb)
	require.NoError(t, err)
	require.NotNil(t, st[orb].Resize, "待批准的申请在 orb 视图里")

	e.approve(orb, r.ID)
	assert.Equal(t, "large", e.orb(orb).Type)
	assert.Empty(t, e.o.Snapshots(), "就地调整不换 orb")
	e.waitText(th, "已换成 large")

	// orb 还在运行：线程空闲也不恢复
	e.waitIdle(th)
	e.s.SweepResizes(e.ctx)
	assert.Equal(t, "large", e.orb(orb).Type)

	e.freeze(orb)
	e.s.SweepResizes(e.ctx)
	assert.Equal(t, "medium", e.orb(orb).Type)
	e.waitResize(r.ID, apigen.OrbResizeRestored)
}

// 占用放不进原配置时留着现在的配置，记下原因，之后再试。
func TestResizeRestoreWaitsUntilUsageFits(t *testing.T) {
	e, th, orb := newResizeEnv(t, true)
	r := e.request(orb, th, "large")
	e.approve(orb, r.ID)
	e.o.OnResize(func(string, string) error {
		return fmt.Errorf("%w: /tmp 已用的空间超过 4096 MiB", orbs.ErrResizeBusy)
	})
	e.freeze(orb)
	e.s.SweepResizes(e.ctx)
	assert.Equal(t, "large", e.orb(orb).Type)
	st, err := e.s.SwapStates(e.ctx, orb)
	require.NoError(t, err)
	require.NotNil(t, st[orb].Resize)
	assert.Equal(t, apigen.OrbResizeApplied, st[orb].Resize.State)
	require.NotNil(t, st[orb].Resize.Error)
	assert.Equal(t, "/tmp 已用的空间超过 4096 MiB", *st[orb].Resize.Error)

	_, err = e.s.RestoreResize(e.ctx, orb, r.ID)
	assert.Equal(t, threads.CodeResizeBusy, errCodeOf(err), "主人手动恢复也一样")

	e.o.OnResize(nil)
	e.s.SweepResizes(e.ctx)
	assert.Equal(t, "medium", e.orb(orb).Type)
}

// 主人可以批准一台冻结着的 orb 的申请：那次冻结发生在扩容之前，不能让扩容刚生效就被恢复。
func TestResizeApprovedWhileFrozenIsKept(t *testing.T) {
	e, th, orb := newResizeEnv(t, true)
	r := e.request(orb, th, "large")
	e.o.SetState(orb, orbs.StateFrozen)
	before := e.orb(orb).StateChangedAt
	time.Sleep(2 * time.Millisecond)
	e.approve(orb, r.ID)
	if o := e.orb(orb); o.State == orbs.StateFrozen { // 还没被结果消息唤醒
		require.Equal(t, before, o.StateChangedAt)
	}
	e.s.SweepResizes(e.ctx)
	assert.Equal(t, "large", e.orb(orb).Type)
}

func TestResizeDeclined(t *testing.T) {
	e, th, orb := newResizeEnv(t, true)
	r := e.request(orb, th, "large")
	_, err := e.s.RequestResize(e.ctx, orb, th, "xlarge", "x")
	assert.Equal(t, threads.CodeResizePending, errCodeOf(err), "同时至多一条")

	_, err = e.s.DecideResize(e.ctx, orb, r.ID, false)
	require.NoError(t, err)
	e.waitText(th, "没有同意")
	assert.Equal(t, "medium", e.orb(orb).Type)
	_, err = e.s.DecideResize(e.ctx, orb, r.ID, true)
	assert.Equal(t, threads.CodeResizeNotPending, errCodeOf(err), "拒绝之后不能再批准")
	e.request(orb, th, "large")
}

func TestResizeFailureLeavesTheOrbAlone(t *testing.T) {
	e, th, orb := newResizeEnv(t, true)
	e.o.OnResize(func(string, string) error { return errors.New("docker 出错") })
	r := e.request(orb, th, "large")
	_, err := e.s.DecideResize(e.ctx, orb, r.ID, true)
	require.NoError(t, err)
	e.waitResize(r.ID, apigen.OrbResizeFailed)
	assert.Equal(t, "medium", e.orb(orb).Type)
	e.waitText(th, "没有换成")
}

// 连续扩容两次：恢复时回到最初的类型，不是中间那个。
func TestResizeTwiceRestoresTheOriginalType(t *testing.T) {
	e, th, orb := newResizeEnv(t, true)
	a := e.request(orb, th, "large")
	e.approve(orb, a.ID)
	b := e.request(orb, th, "xlarge")
	e.approve(orb, b.ID)
	st, from := e.resizeRow(a.ID)
	assert.Equal(t, string(apigen.OrbResizeSuperseded), st)
	_, from = e.resizeRow(b.ID)
	assert.Equal(t, "medium", from)
	e.freeze(orb)
	e.s.SweepResizes(e.ctx)
	assert.Equal(t, "medium", e.orb(orb).Type)
}

// 控制面在批准之后、得到结果之前重启：续作，不丢主人的决定。
func TestResizeResumesAfterRestart(t *testing.T) {
	e, th, orb := newResizeEnv(t, true)
	r := e.request(orb, th, "large")
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE orb_resizes SET state = 'applying', decided_at = 1 WHERE id = ?`, r.ID)
	require.NoError(t, err)
	e.restart()
	e.waitResize(r.ID, apigen.OrbResizeApplied)
	assert.Equal(t, "large", e.orb(orb).Type)
}

// 不能就地调整的（provider 不支持，或改成不限资源）：批准后走热换，不自动换回。
func TestResizeFallsBackToSwap(t *testing.T) {
	for name, tc := range map[string]struct {
		live bool
		typ  string
	}{"provider 不支持": {false, "large"}, "改成不限资源": {true, "free"}} {
		t.Run(name, func(t *testing.T) {
			e, th, orb := newResizeEnv(t, tc.live)
			var calls atomic.Int32
			e.o.OnResize(func(string, string) error { calls.Add(1); return nil })
			r := e.request(orb, th, tc.typ)
			assert.Equal(t, apigen.OrbResizeSwap, r.Mode)
			_, err := e.s.DecideResize(e.ctx, orb, r.ID, true)
			require.NoError(t, err)
			e.waitResize(r.ID, apigen.OrbResizeSwapped)
			require.Eventually(t, func() bool { return e.orbOf(th) != orb }, 20*time.Second, 10*time.Millisecond)
			assert.Equal(t, tc.typ, e.orb(e.orbOf(th)).Type)
			e.waitText(th, "需要换一台机器")
			assert.Zero(t, calls.Load())
		})
	}
}

// 热换没有被受理时，申请留在待批准，主人可以再试。
func TestResizeStaysPendingWhenSwapIsRefused(t *testing.T) {
	e, th, orb := newResizeEnv(t, false)
	r := e.request(orb, th, "large")
	e.swap(orb, "xlarge")
	_, err := e.s.DecideResize(e.ctx, orb, r.ID, true)
	require.Error(t, err)
	st, _ := e.resizeRow(r.ID)
	assert.Equal(t, string(apigen.OrbResizePending), st)
}

func TestResizeRequestValidation(t *testing.T) {
	e, th, orb := newResizeEnv(t, true)
	for name, tc := range map[string][2]string{
		"已经是这个类型": {"medium", "x"}, "没有这个类型": {"huge", "x"}, "没写理由": {"large", " "},
	} {
		_, err := e.s.RequestResize(e.ctx, orb, th, tc[0], tc[1])
		assert.Equal(t, "invalid", errCodeOf(err), name)
	}
	r := e.request(orb, th, "large")
	_, err := e.s.DecideResize(e.ctx, "orb-01jcz8m3w4x5y6z7a8b9c0d1e2", r.ID, true)
	assert.ErrorIs(t, err, threads.ErrNotFound, "别的 orb 的申请")
}
