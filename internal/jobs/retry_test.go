package jobs

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

// retryFixture 用可拨动的时钟认领与上报。
type retryFixture struct {
	*fixture
	t     *testing.T
	clock time.Time
}

func newRetryFixture(t *testing.T) *retryFixture {
	f := &retryFixture{fixture: newFixture(t), t: t, clock: time.Now()}
	f.q.Now = func() time.Time { return f.clock }
	f.q.RetryDelay = DefaultRetryDelay
	return f
}

func (f *retryFixture) enqueue(orbID, op string) db.Job {
	f.t.Helper()
	if orbID != "" {
		_, err := f.st.DB.Exec(`INSERT INTO orbs (id, provider_id, type, cpus, memory_mb, image, state, state_changed_at, token_hash, created_at)
			VALUES (?, ?, 'small', 1, 1, 'i', 'ready', 1, ?, 1) ON CONFLICT DO NOTHING`, orbID, f.prov.ID, orbID)
		require.NoError(f.t, err)
	}
	f.clock = f.clock.Add(time.Millisecond) // 入队时间各不相同
	j, err := f.q.Enqueue(context.Background(), f.prov.ID, orbID, op, map[string]any{"snapshotId": "s"})
	require.NoError(f.t, err)
	return j
}

func (f *retryFixture) claim() *db.Job {
	f.t.Helper()
	j, ok, err := f.q.Claim(context.Background(), f.prov.ID, "", 0)
	require.NoError(f.t, err)
	if !ok {
		return nil
	}
	return &j
}

// fail 上报失败，返回这个任务要等多久才能再认领。
func (f *retryFixture) fail(j *db.Job, msg string) time.Duration {
	f.t.Helper()
	ctx := context.Background()
	require.NoError(f.t, f.q.Complete(ctx, f.prov.ID, j.ID, j.ClaimGen, Result{Error: msg}))
	row, err := f.st.Q.GetJob(ctx, j.ID)
	require.NoError(f.t, err)
	if row.State != StateQueued {
		require.Equal(f.t, StateFailed, row.State)
		return -1
	}
	return time.UnixMilli(*row.LeaseUntil).Sub(f.clock).Round(100 * time.Millisecond)
}

// Docker 抖动几秒：三次尝试要隔开，不能一眨眼就用完、让新线程直接报错。
func TestFailedAttemptsAreSpacedOut(t *testing.T) {
	f := newRetryFixture(t)
	job := f.enqueue("orb-a", OpSpawn)
	for _, want := range []time.Duration{2 * time.Second, 8 * time.Second} {
		j := f.claim()
		require.NotNil(t, j)
		assert.Equal(t, job.ID, j.ID)
		assert.Equal(t, want, f.fail(j, "docker start: containerd is restarting"))
		assert.Nil(t, f.claim(), "没到点不给")
		f.clock = f.clock.Add(want)
	}
	assert.EqualValues(t, -1, f.fail(f.claim(), "docker start: containerd is restarting"), "第三次失败才算失败")
}

// 删除一直不成功也不放弃：放弃之后环境或快照就永远留在宿主机上。隔得越来越久，但不超过 10 分钟。
func TestDeletesNeverGiveUp(t *testing.T) {
	for _, op := range []string{OpDelete, OpDeleteSnapshot} {
		t.Run(op, func(t *testing.T) {
			f := newRetryFixture(t)
			job := f.enqueue("orb-a", op)
			var waits []time.Duration
			for range 40 {
				j := f.claim()
				require.NotNil(t, j)
				require.Equal(t, job.ID, j.ID)
				wait := f.fail(j, "docker rm: device or resource busy")
				waits = append(waits, wait)
				f.clock = f.clock.Add(wait + 100*time.Millisecond)
			}
			assert.Equal(t, 2*time.Second, waits[0])
			assert.Equal(t, 10*time.Minute, waits[len(waits)-1])
			require.NoError(t, f.q.Complete(context.Background(), f.prov.ID, job.ID, f.claim().ClaimGen, Result{OK: true}))
			f.mu.Lock()
			defer f.mu.Unlock()
			assert.Equal(t, []bool{true}, f.oks)
		})
	}
}

// 删不掉的快照只是挂在某台 orb 名下排队：它等下一次时，这台 orb 自己的任务照常执行。
func TestStuckSnapshotDeletionDoesNotBlockItsOrb(t *testing.T) {
	f := newRetryFixture(t)
	f.enqueue("orb-a", OpDeleteSnapshot)
	spawn := f.enqueue("orb-a", OpSpawn)
	j := f.claim()
	require.Equal(t, OpDeleteSnapshot, j.Op, "同一台 orb 的任务按先后执行")
	assert.Nil(t, f.claim())
	f.fail(j, "docker rmi: conflict: image is being used by container")
	got := f.claim()
	require.NotNil(t, got)
	assert.Equal(t, spawn.ID, got.ID)
}

// 快照与删除同时最多两件：provider 至少有四个工作协程，新建线程不用等它们做完；新建还排在别的前面。
func TestSpawnsDoNotWaitForSnapshotsAndDeletions(t *testing.T) {
	f := newRetryFixture(t)
	for _, orb := range []string{"orb-a", "orb-b", "orb-c"} {
		f.enqueue(orb, OpSnapshot)
	}
	f.enqueue("orb-d", OpDelete)
	pause := f.enqueue("orb-e", OpPause)
	first, second := f.claim(), f.claim()
	assert.Equal(t, []string{OpSnapshot, OpSnapshot}, []string{first.Op, second.Op})
	spawn := f.enqueue("orb-new", OpSpawn)
	got := []string{f.claim().ID, f.claim().ID}
	assert.Equal(t, []string{spawn.ID, pause.ID}, got)
	assert.Nil(t, f.claim(), "已有两份快照在拍，别的快照与删除等着")
	require.NoError(t, f.q.Complete(context.Background(), f.prov.ID, first.ID, first.ClaimGen, Result{OK: true}))
	assert.Equal(t, OpSnapshot, f.claim().Op)
	require.NoError(t, f.q.Complete(context.Background(), f.prov.ID, second.ID, second.ClaimGen, Result{OK: true}))
	assert.Equal(t, OpDelete, f.claim().Op)
}

// 名额不够：能腾出来就等着再试，不算失败；腾不出来马上失败，不白等。
func TestCapacityWaitsOnlyWhenRoomCanBeMade(t *testing.T) {
	f := newRetryFixture(t)
	room := true
	f.q.SetHooks(Hooks{MakeRoom: func(context.Context, db.Job) bool { return room }})
	f.enqueue("orb-a", OpSpawn)
	for range DefaultMaxAttempts + 2 {
		wait := f.fail(f.claim(), "capacity: 运行中的 VM 将达 9 台，超过 limits.max_vms 8")
		require.Positive(t, wait)
		f.clock = f.clock.Add(wait + 100*time.Millisecond)
	}
	room = false
	assert.EqualValues(t, -1, f.fail(f.claim(), "capacity: 运行中的 VM 将达 9 台，超过 limits.max_vms 8"))
}
