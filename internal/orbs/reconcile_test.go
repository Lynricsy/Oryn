package orbs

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
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// failWrites 让满足 when 的写入出错（模拟数据库繁忙），返回恢复函数。
func (h *harness) failWrites(event, when string) (restore func()) {
	h.t.Helper()
	ctx := context.Background()
	_, err := h.st.DB.ExecContext(ctx, "CREATE TRIGGER inject_failure BEFORE "+event+" WHEN "+when+" BEGIN SELECT RAISE(ABORT, 'injected write failure'); END")
	require.NoError(h.t, err)
	return func() {
		h.t.Helper()
		_, err := h.st.DB.ExecContext(ctx, "DROP TRIGGER inject_failure")
		require.NoError(h.t, err)
	}
}

func (h *harness) failState(to string) (restore func()) {
	h.t.Helper()
	return h.failWrites("UPDATE OF state ON orbs", "NEW.state = '"+to+"'")
}

// stuck 等 orb 停在 state（任务都已结束）并确认它确实不再前进，然后恢复写入。
func (h *harness) stuck(orbID, state string, restore func()) {
	h.t.Helper()
	h.waitState(orbID, state, 10*time.Second)
	require.Eventually(h.t, func() bool {
		pending, err := h.st.Q.ListUnfinishedJobsByOrb(context.Background(), &orbID)
		return err == nil && len(pending) == 0
	}, 10*time.Second, 20*time.Millisecond)
	time.Sleep(300 * time.Millisecond)
	orb, err := h.svc.Get(context.Background(), orbID)
	require.NoError(h.t, err)
	require.Equal(h.t, state, orb.State)
	restore()
}

func count(list []string, v string) (n int) {
	for _, s := range list {
		if s == v {
			n++
		}
	}
	return n
}

// 状态推进写库失败之后，不重启控制面也能走到应有的状态，且任务不重复执行。
func TestStateWriteFailureRecovers(t *testing.T) {
	ctx := context.Background()
	ready := func(t *testing.T) (*harness, *fakeDriver, string) {
		t.Helper()
		drv := newFakeDriver()
		h := newHarness(t, drv, nil, nil)
		orb, err := h.svc.Create(ctx, CreateParams{})
		require.NoError(t, err)
		h.waitState(orb.ID, StateReady, 10*time.Second)
		return h, drv, orb.ID
	}

	t.Run("启动完成", func(t *testing.T) {
		drv := newFakeDriver()
		h := newHarness(t, drv, nil, nil)
		restore := h.failState(StateConnecting)
		orb, err := h.svc.Create(ctx, CreateParams{})
		require.NoError(t, err)
		h.stuck(orb.ID, StateSpawning, restore)
		h.waitState(orb.ID, StateReady, 5*time.Second)
		assert.Equal(t, 1, drv.countOps("spawn"))
		assert.Equal(t, []string{"setup.run"}, drv.orbd(orb.ID).methods())
	})
	t.Run("开始准备", func(t *testing.T) {
		drv := newFakeDriver()
		h := newHarness(t, drv, nil, nil)
		restore := h.failState(StateSettingUp)
		orb, err := h.svc.Create(ctx, CreateParams{})
		require.NoError(t, err)
		h.stuck(orb.ID, StateConnecting, restore)
		h.waitState(orb.ID, StateReady, 5*time.Second)
		assert.Equal(t, 1, drv.countOps("spawn"))
	})
	t.Run("准备完成", func(t *testing.T) {
		drv := newFakeDriver()
		h := newHarness(t, drv, nil, nil)
		restore := h.failWrites("UPDATE OF state ON orbs", "NEW.state IN ('ready', 'connecting') AND OLD.state = 'setting_up'")
		orb, err := h.svc.Create(ctx, CreateParams{})
		require.NoError(t, err)
		h.stuck(orb.ID, StateSettingUp, restore)
		h.waitState(orb.ID, StateReady, 5*time.Second)
		assert.Equal(t, 1, drv.countOps("spawn"))
	})
	t.Run("准备失败", func(t *testing.T) {
		h := newHarness(t, newFakeDriver(), brokenSetup{}, nil)
		restore := h.failWrites("UPDATE OF state ON orbs", "OLD.state = 'setting_up'")
		orb, err := h.svc.Create(ctx, CreateParams{})
		require.NoError(t, err)
		h.stuck(orb.ID, StateSettingUp, restore)
		h.waitState(orb.ID, StateFailed, 5*time.Second)
	})
	t.Run("连接超时", func(t *testing.T) {
		drv := newFakeDriver()
		drv.noConnect = true
		h := newHarness(t, drv, nil, func(c *Config) { c.ConnectTimeout = 200 * time.Millisecond })
		restore := h.failState(StateFailed)
		orb, err := h.svc.Create(ctx, CreateParams{})
		require.NoError(t, err)
		h.stuck(orb.ID, StateConnecting, restore)
		h.waitState(orb.ID, StateFailed, 5*time.Second)
	})
	t.Run("冻结完成，期间要求过唤醒", func(t *testing.T) {
		h, drv, id := ready(t)
		restore := h.failState(StateFrozen)
		require.NoError(t, h.svc.Pause(ctx, id, PauseFreeze))
		require.NoError(t, h.svc.Wake(ctx, id))
		h.stuck(id, StateFreezing, restore)
		h.waitState(id, StateReady, 5*time.Second)
		assert.Equal(t, 1, drv.countOps("pause"))
		assert.Equal(t, 2, drv.countOps("spawn"))
	})
	t.Run("延迟唤醒", func(t *testing.T) {
		h, drv, id := ready(t)
		restore := h.failState(StateWaking)
		require.NoError(t, h.svc.Pause(ctx, id, PauseFreeze))
		require.NoError(t, h.svc.Wake(ctx, id))
		h.stuck(id, StateFrozen, restore)
		h.waitState(id, StateReady, 5*time.Second)
		assert.Equal(t, 2, drv.countOps("spawn"))
	})
	t.Run("停机任务入队", func(t *testing.T) {
		h, drv, id := ready(t)
		restore := h.failWrites("INSERT ON jobs", "NEW.op = 'pause'")
		require.NoError(t, h.svc.Pause(ctx, id, PauseStop))
		h.stuck(id, StateStopping, restore)
		h.waitState(id, StateStopped, 5*time.Second)
		assert.Equal(t, 1, drv.countOps("pause"))
	})
	t.Run("停机完成", func(t *testing.T) {
		h, drv, id := ready(t)
		restore := h.failState(StateStopped)
		require.NoError(t, h.svc.Pause(ctx, id, PauseStop))
		h.stuck(id, StateStopping, restore)
		h.waitState(id, StateStopped, 5*time.Second)
		assert.Equal(t, 1, drv.countOps("pause"))
		assert.Equal(t, 1, count(drv.orbd(id).methods(), "shutdown"))
	})
	t.Run("删除完成", func(t *testing.T) {
		h, drv, id := ready(t)
		restore := h.failState(StateDeleted)
		require.NoError(t, h.svc.Delete(ctx, id))
		h.stuck(id, StateDeleting, restore)
		h.waitState(id, StateDeleted, 5*time.Second)
		assert.Equal(t, 1, drv.countOps("delete"))
	})
	t.Run("runner 上线", func(t *testing.T) {
		h := newHarness(t, newFakeDriver(), fakeSetup{}, nil)
		r, tok, err := h.svc.CreateRunner(ctx, "box")
		require.NoError(t, err)
		restore := h.failState(StateReady)
		fr := &fakeRunner{url: h.srv.URL, token: tok}
		fr.connect(t)
		t.Cleanup(fr.disconnect)
		h.stuck(r.OrbID, StateConnecting, restore)
		h.waitState(r.OrbID, StateReady, 5*time.Second)
	})
	t.Run("runner 离线", func(t *testing.T) {
		h := newHarness(t, newFakeDriver(), fakeSetup{}, nil)
		timers := captureTimers(h.svc)
		fire := func() {
			select {
			case fn := <-timers:
				fn()
			case <-time.After(5 * time.Second):
				t.Fatal("没有离线定时器")
			}
		}
		r, tok, err := h.svc.CreateRunner(ctx, "box")
		require.NoError(t, err)
		fr := &fakeRunner{url: h.srv.URL, token: tok}
		fr.connect(t)
		h.waitState(r.OrbID, StateReady, 5*time.Second)
		restore := h.failState(StateStopped)
		fr.disconnect()
		fire()
		h.stuck(r.OrbID, StateReady, restore)
		fire()
		h.waitState(r.OrbID, StateStopped, 5*time.Second)
	})
}

type brokenSetup struct{}

func (brokenSetup) Plan(context.Context, db.Orb) (SetupPlan, error) {
	return SetupPlan{}, errors.New("no plan")
}

// busySetup 头一次准备参数时数据库正忙。
type busySetup struct{ calls atomic.Int32 }

func (b *busySetup) Plan(context.Context, db.Orb) (SetupPlan, error) {
	if b.calls.Add(1) == 1 {
		return SetupPlan{}, fmt.Errorf("读取 orb 的项目: %w", context.DeadlineExceeded)
	}
	return SetupPlan{}, nil
}

// 准备参数时数据库暂时忙：环境不判失败，由周期对账接着走完，不用主人再唤醒一次。
func TestSetupPlanRetriesWhenDatabaseBusy(t *testing.T) {
	setup := &busySetup{}
	h := newHarness(t, newFakeDriver(), setup, func(c *Config) { c.EvalInterval = 20 * time.Millisecond })
	orb, err := h.svc.Create(context.Background(), CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)
	assert.NotContains(t, h.eventSeq(orb.ID), "setting_up>failed")
}

// 周期对账不打断正常推进中的 orb：脚本、停机都远慢于对账周期时，状态依次变化，每一步只执行一次。
func TestReconcileLeavesRunningOrbsAlone(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	var setups atomic.Int32
	slow := 600 * time.Millisecond
	drv.onSetup = func(string, string, apigen.LinkCtlSetupRunParams) apigen.LinkCtlSetupRunResult {
		setups.Add(1)
		time.Sleep(slow)
		return apigen.LinkCtlSetupRunResult{Ok: true, SetupRan: true}
	}
	drv.onCall = func(method string) {
		if method == "shutdown" {
			time.Sleep(slow)
		}
	}
	drv.afterSpawn = func(string) { time.Sleep(slow) }
	h := newHarness(t, drv, nil, func(c *Config) { c.EvalInterval = 20 * time.Millisecond })
	orb, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseStop))
	h.waitState(orb.ID, StateStopped, 10*time.Second)
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.waitState(orb.ID, StateReady, 10*time.Second)
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseFreeze))
	h.waitState(orb.ID, StateFrozen, 10*time.Second)
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseStop)) // 先解冻再停机
	h.waitState(orb.ID, StateStopped, 10*time.Second)
	require.NoError(t, h.svc.Delete(ctx, orb.ID))
	h.waitState(orb.ID, StateDeleted, 10*time.Second)

	assert.Equal(t, []string{
		">requested", "requested>spawning", "spawning>connecting", "connecting>setting_up", "setting_up>ready",
		"ready>stopping", "stopping>stopped",
		"stopped>waking", "waking>connecting", "connecting>resuming", "resuming>ready",
		"ready>freezing", "freezing>frozen", "frozen>stopping", "stopping>stopped", "stopped>deleting", "deleting>deleted",
	}, h.eventSeq(orb.ID))
	assert.EqualValues(t, 2, setups.Load())
	assert.Equal(t, 3, drv.countOps("spawn"))
	assert.Equal(t, 3, drv.countOps("pause"))
	assert.Equal(t, 1, drv.countOps("delete"))
	assert.Equal(t, 2, count(drv.orbd(orb.ID).methods(), "shutdown"))
}
