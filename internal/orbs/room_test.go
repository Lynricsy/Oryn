package orbs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// Firecracker 名额占满：停掉冻结最久的一台再试，正在停的时候不多停；没有冻结的可停时新建照常失败。
func TestSpawnStopsLongestFrozenWhenFull(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, nil)
	b.q.SetHooks(jobs.Hooks{OnFinished: b.svc.onJobFinished, MakeRoom: b.svc.makeRoom})
	clock := time.Now()
	b.q.Now = func() time.Time { return clock }
	newer := b.orb(StateFrozen, 200)
	oldest := b.orb(StateFrozen, 100)
	moving := b.orb(StateFrozen, 50)
	b.swapOp(moving.ID, "", "quiesce")
	inUse := b.orb(StateReady, 10)
	fresh := b.orb(StateRequested, 300)
	job, err := b.q.Enqueue(ctx, b.provID, fresh.ID, jobs.OpSpawn, nil)
	require.NoError(t, err)
	full := func() db.Job {
		t.Helper()
		for {
			j, ok, err := b.q.Claim(ctx, b.provID, "", 0)
			require.NoError(t, err)
			require.True(t, ok)
			if j.ID == job.ID {
				require.NoError(t, b.q.Complete(ctx, b.provID, j.ID, j.ClaimGen, jobs.Result{Error: "capacity: 运行中的 VM 将达 9 台，超过 limits.max_vms 8"}))
				break
			}
		}
		clock = clock.Add(5 * time.Second)
		row, err := b.st.Q.GetJob(ctx, job.ID)
		require.NoError(t, err)
		return row
	}

	assert.Equal(t, jobs.StateQueued, full().State, "等腾出名额，不算失败")
	assert.Equal(t, StateStopping, b.state(oldest.ID))
	assert.Equal(t, StateFrozen, b.state(newer.ID))
	assert.Equal(t, jobs.StateQueued, full().State)
	assert.Equal(t, StateFrozen, b.state(newer.ID), "已有一台正在停，先等它")

	_, err = b.st.DB.Exec(`UPDATE orbs SET state = 'stopped' WHERE id = ?`, oldest.ID)
	require.NoError(t, err)
	assert.Equal(t, jobs.StateQueued, full().State)
	assert.Equal(t, StateStopping, b.state(newer.ID))

	_, err = b.st.DB.Exec(`UPDATE orbs SET state = 'stopped' WHERE id = ?`, newer.ID)
	require.NoError(t, err)
	assert.Equal(t, jobs.StateFailed, full().State, "剩下的都在用或在搬迁：直接报错")
	assert.Equal(t, StateFailed, b.state(fresh.ID))
	assert.Equal(t, StateReady, b.state(inUse.ID))
	assert.Equal(t, StateFrozen, b.state(moving.ID))
}

// 只为真有人在等的启动停别人：预热池补位、预先构建、已经在删除的都不停。
func TestMakeRoomOnlyForOrbsSomeoneWaitsFor(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, nil)
	frozen := b.orb(StateFrozen, 1)
	for _, c := range []struct{ state, pool string }{{StateSpawning, PoolWarming}, {StateSpawning, PoolPrebuild}, {StateDeleting, ""}} {
		o := b.orb(c.state, 2)
		if c.pool != "" {
			_, err := b.st.DB.Exec(`UPDATE orbs SET pool_state = ? WHERE id = ?`, c.pool, o.ID)
			require.NoError(t, err)
		}
		assert.False(t, b.svc.makeRoom(ctx, db.Job{ProviderID: b.provID, OrbID: &o.ID}))
		assert.Equal(t, StateFrozen, b.state(frozen.ID))
	}
}

// 宿主重启之后，冻结的机器早已不在运行：停机前的解冻要重新启动它，没有名额时直接停机，不等自己腾名额，也不标成失败。
func TestStoppingAFrozenOrbDoesNotNeedRoom(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, nil)
	b.q.SetHooks(jobs.Hooks{OnFinished: b.svc.onJobFinished, MakeRoom: b.svc.makeRoom})
	o := b.orb(StateFrozen, 1)
	require.NoError(t, b.svc.Pause(ctx, o.ID, PauseStop))
	j, ok, err := b.q.Claim(ctx, b.provID, "", 0)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, jobs.OpSpawn, j.Op)
	require.NoError(t, b.q.Complete(ctx, b.provID, j.ID, j.ClaimGen, jobs.Result{Error: "capacity: 运行中的 VM 将达 9 台，超过 limits.max_vms 8"}))
	require.Eventually(t, func() bool { j, ok, err = b.q.Claim(ctx, b.provID, "", 0); return err == nil && ok }, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, jobs.OpPause, j.Op)
	require.NoError(t, b.q.Complete(ctx, b.provID, j.ID, j.ClaimGen, jobs.Result{OK: true}))
	assert.Equal(t, StateStopped, b.state(o.ID))
}

// 早先的版本删除失败三次就放弃：控制面启动时接着删。只认删除失败的；别的失败、之后又用起来的、还有线程的都不动。
func TestStartupRetriesAbandonedDeletes(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, nil)
	event := func(o db.Orb, from, to string) {
		require.NoError(t, b.st.Q.InsertOrbEvent(ctx, db.InsertOrbEventParams{OrbID: o.ID, Ts: 2, FromState: from, ToState: to, Detail: "{}"}))
	}
	abandoned := b.orb(StateFailed, 1)
	event(abandoned, StateDeleting, StateFailed)
	broken := b.orb(StateFailed, 1)
	event(broken, StateWaking, StateFailed)
	revived := b.orb(StateFailed, 1)
	event(revived, StateDeleting, StateFailed)
	event(revived, StateFailed, StateWaking)
	event(revived, StateWaking, StateFailed)
	owned := b.orb(StateFailed, 1)
	event(owned, StateDeleting, StateFailed)
	b.thread(owned.ID, true)

	b.svc.recover(ctx)
	assert.Equal(t, StateDeleting, b.state(abandoned.ID))
	for _, o := range []db.Orb{broken, revived, owned} {
		assert.Equal(t, StateFailed, b.state(o.ID))
	}
}

// 删除环境失败：一直停在删除中接着试，成功后才算删掉。
func TestDeleteKeepsTryingUntilTheMachineIsGone(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, nil)
	clock := time.Now()
	b.q.Now = func() time.Time { return clock }
	o := b.orb(StateFrozen, 1)
	require.NoError(t, b.svc.Delete(ctx, o.ID))
	for range jobs.DefaultMaxAttempts + 2 {
		j, ok, err := b.q.Claim(ctx, b.provID, "", 0)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, b.q.Complete(ctx, b.provID, j.ID, j.ClaimGen, jobs.Result{Error: "docker rm: device or resource busy"}))
		require.Equal(t, StateDeleting, b.state(o.ID))
		clock = clock.Add(15 * time.Minute)
	}
	j, _, err := b.q.Claim(ctx, b.provID, "", 0)
	require.NoError(t, err)
	require.NoError(t, b.q.Complete(ctx, b.provID, j.ID, j.ClaimGen, jobs.Result{OK: true}))
	assert.Equal(t, StateDeleted, b.state(o.ID))
}
