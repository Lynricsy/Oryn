package orbs

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func (d *fakeDriver) setSpawnErr(msg string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.spawnErr = msg
}

func (d *fakeDriver) lastSpawn() apigen.JobSpawnParams {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.spawns[len(d.spawns)-1]
}

func (h *harness) orbView(orbID string) apigen.Orb {
	h.t.Helper()
	o, err := h.svc.Get(context.Background(), orbID)
	require.NoError(h.t, err)
	v, err := View(context.Background(), h.st.Q, o)
	require.NoError(h.t, err)
	return v
}

// waitMissing 等 orb 报出 reason。
func (h *harness) waitMissing(orbID, reason string) apigen.Orb {
	h.t.Helper()
	var v apigen.Orb
	require.Eventually(h.t, func() bool {
		v = h.orbView(orbID)
		return v.Missing != nil && v.Missing.Reason == reason
	}, 10*time.Second, 10*time.Millisecond, "等 %s", reason)
	return v
}

func stoppedOrb(t *testing.T, h *harness) db.Orb {
	t.Helper()
	ctx := context.Background()
	orb, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseStop))
	return h.waitState(orb.ID, StateStopped, 15*time.Second)
}

// 机器确认不在：进入 failed 并记下，只问一次；任何自动唤醒都被拒绝（控制面重启后也是），主人重新查找才再问，找到就照常接上。
func TestLostOrbWaitsForOwner(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	orb := stoppedOrb(t, h)
	assert.Equal(t, new(false), drv.lastSpawn().MustExist, "没就绪过：允许新建")

	drv.setSpawnErr("orb_lost: missing: no container")
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.waitState(orb.ID, StateFailed, 10*time.Second)
	assert.Equal(t, new(true), drv.lastSpawn().MustExist)
	assert.Equal(t, 2, drv.countOps("spawn"), "确认不在就不再重试")
	v := h.orbView(orb.ID)
	require.NotNil(t, v.Missing)
	assert.Equal(t, apigen.OrbMissingKindLost, v.Missing.Kind)
	assert.Equal(t, "missing", v.Missing.Reason)
	assert.Equal(t, "no container", v.Missing.Detail)

	wake := func() {
		t.Helper()
		assert.ErrorIs(t, h.svc.Wake(ctx, orb.ID), ErrOrbLost)
		assert.ErrorIs(t, h.svc.WakeIf(ctx, orb.ID, func(*db.Queries) error { return nil }), ErrOrbLost)
		assert.ErrorIs(t, h.svc.EnsureUsable(ctx, orb.ID, "fs", true, time.Second), ErrOrbLost)
		assert.NoError(t, h.svc.Revive(ctx, orb.ID), "只对 ready 有效")
	}
	wake()
	h.svc.recover(ctx) // 重启后的对账
	wake()
	assert.Equal(t, 2, drv.countOps("spawn"))
	assert.Equal(t, StateFailed, h.waitState(orb.ID, StateFailed, time.Second).State)

	require.NoError(t, h.svc.Recheck(ctx, orb.ID))
	require.Eventually(t, func() bool { return drv.countOps("spawn") == 3 }, 10*time.Second, 10*time.Millisecond)
	h.waitState(orb.ID, StateFailed, 10*time.Second)
	assert.NotNil(t, h.orbView(orb.ID).Missing, "还是没有")

	drv.setSpawnErr("")
	require.NoError(t, h.svc.Recheck(ctx, orb.ID))
	h.waitState(orb.ID, StateReady, 10*time.Second)
	assert.Nil(t, h.orbView(orb.ID).Missing)
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseStop))
	h.waitState(orb.ID, StateStopped, 15*time.Second)
	require.NoError(t, h.svc.Wake(ctx, orb.ID), "找到之后照常唤醒")
}

// 暂时查不到：停在 waking，同一条任务一直等着，次数不用完、也不进 failed；恢复后接上。
func TestUnavailableOrbKeepsWaiting(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	orb := stoppedOrb(t, h)

	drv.setSpawnErr("orb_unavailable: runtime_unreachable: Cannot connect to the Docker daemon")
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	v := h.waitMissing(orb.ID, "runtime_unreachable")
	assert.Equal(t, apigen.OrbMissingKindUnavailable, v.Missing.Kind)
	require.Eventually(t, func() bool { return h.countEvents(orb.ID, EventMissing) > 0 }, 5*time.Second, 10*time.Millisecond, "推送给页面")
	for n := 3; n < 3+jobs.DefaultMaxAttempts+1; n++ {
		require.NoError(t, h.svc.Recheck(ctx, orb.ID))
		require.Eventually(t, func() bool { return drv.countOps("spawn") == n }, 10*time.Second, 10*time.Millisecond)
	}
	h.waitMissing(orb.ID, "runtime_unreachable")
	assert.Equal(t, StateWaking, h.waitState(orb.ID, StateWaking, time.Second).State)
	list, err := h.st.Q.ListUnfinishedJobsByOrb(ctx, &orb.ID)
	require.NoError(t, err)
	assert.Len(t, list, 1)

	drv.setSpawnErr("")
	require.NoError(t, h.svc.Recheck(ctx, orb.ID))
	h.waitState(orb.ID, StateReady, 10*time.Second)
	assert.Nil(t, h.orbView(orb.ID).Missing)
}

// 查不到的时候主人删除线程：不被等着的 spawn 挡住。
func TestDeleteUnavailableOrb(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	orb := stoppedOrb(t, h)
	drv.setSpawnErr("orb_unavailable: store_mismatch: x")
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.waitMissing(orb.ID, "store_mismatch")
	require.NoError(t, h.svc.Delete(ctx, orb.ID))
	h.waitState(orb.ID, StateDeleted, 15*time.Second)
}

// 旧 provider 找不到机器就新建：就绪过的 orb 不交给它，新的 orb 照常创建；升级后接着做。
func TestOldProviderNotGivenRespawns(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	orb := stoppedOrb(t, h)
	caps := func(must string) {
		_, err := h.st.DB.ExecContext(ctx, `UPDATE providers SET capabilities = '{"freeze":true,"snapshot":true`+must+`}' WHERE id = ?`, h.provID)
		require.NoError(t, err)
	}
	caps("")
	n := drv.countOps("spawn")
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	v := h.waitMissing(orb.ID, "provider_outdated")
	assert.Equal(t, "local", v.Missing.Detail)

	fresh, err := h.svc.Create(ctx, CreateParams{})
	require.NoError(t, err)
	h.waitState(fresh.ID, StateReady, 10*time.Second)
	assert.Equal(t, n+1, drv.countOps("spawn"), "只创建了新的那台")
	assert.Equal(t, StateWaking, h.waitState(orb.ID, StateWaking, time.Second).State)

	caps(`,"mustExist":true`)
	h.q.Signal(h.provID)
	h.waitState(orb.ID, StateReady, 10*time.Second)
}

// 连上来的是一台没用过的机器（容器被人重建、dispatch 脚本新建了一台）：不在上面 resume，标成已丢失。
func TestReplacedMachineIsLost(t *testing.T) {
	drv := newFakeDriver()
	drv.reportConfigured = true
	h := newHarness(t, drv, nil, nil)
	orb, err := h.svc.Create(context.Background(), CreateParams{})
	require.NoError(t, err)
	h.waitState(orb.ID, StateReady, 10*time.Second)
	o := drv.orbd(orb.ID)
	o.mu.Lock()
	o.freshHome = true
	o.mu.Unlock()
	h.reconnect(o, true)
	h.waitState(orb.ID, StateFailed, 10*time.Second)
	v := h.orbView(orb.ID)
	require.NotNil(t, v.Missing)
	assert.Equal(t, "replaced", v.Missing.Reason)
	assert.Equal(t, []string{"setup.run"}, o.methods(), "没有在空机器上 resume")
	assert.ErrorIs(t, h.svc.Wake(context.Background(), orb.ID), ErrOrbLost)
}

// 从损坏的容器里救回来的：原容器还保留着时给出它的名字，下一次不再上报就清掉。
func TestRescuedOrbShowsKeptContainer(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	orb := stoppedOrb(t, h)
	kept := &apigen.JobRescue{Container: "orb-x-dead-1", Until: time.Now().Add(time.Hour).UnixMilli()}
	set := func(r *apigen.JobRescue) {
		drv.mu.Lock()
		drv.rescue = r
		drv.mu.Unlock()
	}
	set(kept)
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.waitState(orb.ID, StateReady, 10*time.Second)
	assert.Equal(t, kept, h.orbView(orb.ID).Rescue)
	set(nil)
	require.NoError(t, h.svc.Pause(ctx, orb.ID, PauseStop))
	h.waitState(orb.ID, StateStopped, 15*time.Second)
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.waitState(orb.ID, StateReady, 10*time.Second)
	assert.Nil(t, h.orbView(orb.ID).Rescue)
}

// provider 离线时任务交不出去：页面要写明，恢复后接着做。
func TestProviderOfflineIsShown(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	orb := stoppedOrb(t, h)
	h.stopProvider()
	_, err := h.st.DB.ExecContext(ctx, `UPDATE providers SET lease_until = 1 WHERE id = ?`, h.provID)
	require.NoError(t, err)
	require.NoError(t, h.svc.Wake(ctx, orb.ID))
	h.waitMissing(orb.ID, "provider_offline")
	require.Eventually(t, func() bool { return h.countEvents(orb.ID, EventMissing) == 1 }, 5*time.Second, 10*time.Millisecond, "推送给页面")
}

// 预热池里还没人用过的 orb 丢了：认领时照旧重建，新线程不会一开场就显示环境丢失。
func TestPoolOrbIsRecreated(t *testing.T) {
	e := newPoolEnv(t, nil)
	ctx := context.Background()
	prj := e.warmProject("app", 1, nil)
	p := e.warmOne(prj)
	require.NoError(t, e.svc.Pause(ctx, p.ID, PauseFreeze))
	e.waitState(p.ID, StateFrozen, 10*time.Second)
	_, ok := e.svc.ClaimPool(ctx, CreateParams{ProjectID: prj})
	require.True(t, ok)
	require.Eventually(t, func() bool {
		o := mustOrb(t, e, p.ID)
		return o.State == StateReady && o.PoolState == nil
	}, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, new(false), e.drv.lastSpawn().MustExist)
	require.NoError(t, e.svc.Pause(ctx, p.ID, PauseFreeze))
	e.waitState(p.ID, StateFrozen, 10*time.Second)
	require.NoError(t, e.svc.Wake(ctx, p.ID))
	e.waitState(p.ID, StateReady, 10*time.Second)
	assert.Equal(t, new(true), e.drv.lastSpawn().MustExist, "归了线程之后就必须是原来那台")
}

// 主人决定不再等一台查不到的环境：停止自动重试，机器与记录都不动；之后可以重新查找。供应端在那之后才找到它，就停下它。
func TestGiveUpMissingOrb(t *testing.T) {
	b := newBare(t, nil)
	ctx := context.Background()
	orb := b.orb(StateReady, 1)
	require.ErrorIs(t, b.svc.GiveUp(ctx, orb.ID), ErrNotMissing)
	waiting := b.orb(StateWaking, 1)
	_, err := b.st.DB.ExecContext(ctx, `INSERT INTO jobs (id, provider_id, orb_id, op, error, created_at) VALUES ('job_wait', ?, ?, 'spawn', 'orb_unavailable: store_mismatch: other disk', 1)`, waiting.ProviderID, waiting.ID)
	require.NoError(t, err)
	require.NoError(t, b.svc.GiveUp(ctx, waiting.ID))
	require.NoError(t, b.svc.GiveUp(ctx, waiting.ID), "可以重来")
	o, err := b.st.Q.GetOrb(ctx, waiting.ID)
	require.NoError(t, err)
	assert.Equal(t, StateFailed, o.State)
	assert.Equal(t, "store_mismatch: other disk", *o.LostReason)
	assert.Empty(t, b.pending(waiting.ID), "不再自动重试")
	require.ErrorIs(t, b.svc.Wake(ctx, waiting.ID), ErrOrbLost)

	b.svc.onJobFinished(ctx, db.Job{ID: "job_late", OrbID: &waiting.ID, Op: jobs.OpSpawn}, true)
	late := b.pending(waiting.ID)
	require.Len(t, late, 1)
	assert.Contains(t, fmt.Sprint(late[0]), "pause")
	assert.Equal(t, StateFailed, b.state(waiting.ID))

	require.NoError(t, b.svc.Recheck(ctx, waiting.ID))
	assert.Equal(t, StateWaking, b.state(waiting.ID))
}
