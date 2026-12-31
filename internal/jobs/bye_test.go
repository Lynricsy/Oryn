package jobs

import (
	"context"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func (f *fixture) bye(t *testing.T, instance string) int {
	t.Helper()
	return f.post(t, "/provider/v1/bye", apigen.ProviderByeRequest{InstanceID: instance}, nil)
}

// 旧 claim 已通过鉴权，但还没续租。先让 bye 提交，再放进一件新任务。
func TestByeFencesLateClaims(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	require.Equal(t, 200, f.post(t, "/provider/v1/hello", hello("old"), nil))
	var fired atomic.Bool
	f.q.hookAfterAuth = func() {
		if fired.CompareAndSwap(false, true) {
			assert.Equal(t, 204, f.bye(t, "old"))
			_, err := f.q.Enqueue(ctx, f.prov.ID, "", OpPause, map[string]any{})
			assert.NoError(t, err)
		}
	}
	claim := func(instance string, out *apigen.ProviderClaimResponse) int {
		return f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: instance, ClaimKey: new("key")}, out)
	}
	var job apigen.ProviderClaimResponse
	assert.Equal(t, 409, claim("old", &job))
	assert.Equal(t, 409, f.post(t, "/provider/v1/hello", hello("old"), nil))
	fsCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := f.doAsync(fsCtx, apigen.ProviderFsRequest{Op: apigen.Roots, OrbID: "orb"})
	require.Eventually(t, func() bool { n, _ := f.q.fs.sizes(); return n == 1 }, time.Second, time.Millisecond)
	assert.Equal(t, 409, f.post(t, "/provider/v1/fs/claim", apigen.ProviderFsClaimRequest{InstanceID: "old"}, nil))
	p, err := f.st.Q.GetProvider(ctx, f.prov.ID)
	require.NoError(t, err)
	assert.Nil(t, p.InstanceID)
	assert.Nil(t, p.LeaseUntil)

	require.Equal(t, 200, f.post(t, "/provider/v1/hello", hello("new"), nil))
	require.Equal(t, 200, claim("new", &job))
	assert.Equal(t, 1, job.Job.Attempt)
	assert.EqualValues(t, 1, job.Job.ClaimGen)
	fr, code := f.claimFs(t, "new")
	require.Equal(t, 200, code)
	assert.Equal(t, "orb", fr.OrbID)
	cancel()
	assert.ErrorIs(t, (<-done).err, context.Canceled)
}

// 任务与文件轮询都已进入等待；不靠入队把它们唤醒，bye 本身就应让它们返回。
func TestByeStopsWaitingClaims(t *testing.T) {
	f := newFixture(t)
	t.Cleanup(f.q.StopWaiting)
	require.Equal(t, 200, f.post(t, "/provider/v1/hello", hello("old"), nil))
	codes := make(chan int, 2)
	go func() {
		codes <- f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "old", WaitSeconds: 30}, nil)
	}()
	go func() {
		codes <- f.post(t, "/provider/v1/fs/claim", apigen.ProviderFsClaimRequest{InstanceID: "old", WaitSeconds: 30}, nil)
	}()
	require.Eventually(t, func() bool {
		f.q.mu.Lock()
		jobs := f.q.signals[f.prov.ID] != nil
		f.q.mu.Unlock()
		f.q.fs.mu.Lock()
		files := f.q.fs.signals[f.prov.ID] != nil
		f.q.fs.mu.Unlock()
		return jobs && files
	}, time.Second, time.Millisecond)
	require.Equal(t, 204, f.bye(t, "old"))
	timeout := time.After(2 * time.Second)
	for range 2 {
		select {
		case code := <-codes:
			assert.Equal(t, 409, code)
		case <-timeout:
			t.Fatal("bye 未结束在等的认领")
		}
	}
}

// 续租已成功，但领取还没有拿到供应端锁。即使唤醒和入队同时发生，也不能拿走新的任务或文件。
func TestByeBeforeDequeue(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	poll, err := f.q.beginClaim(ctx, f.prov.ID, "old")
	require.NoError(t, err)
	defer poll.finish()
	require.Equal(t, 204, f.bye(t, "old"))
	job, err := f.q.Enqueue(ctx, f.prov.ID, "", OpPause, map[string]any{})
	require.NoError(t, err)
	_, found, err := f.q.claim(ctx, f.prov.ID, "", 0, poll)
	require.ErrorIs(t, err, errInstanceExited)
	assert.False(t, found)
	row, err := f.st.Q.GetJob(ctx, job.ID)
	require.NoError(t, err)
	assert.Equal(t, StateQueued, row.State)
	assert.Zero(t, row.Attempt)

	fsCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := f.doAsync(fsCtx, apigen.ProviderFsRequest{Op: apigen.Roots, OrbID: "orb"})
	require.Eventually(t, func() bool { n, _ := f.q.fs.sizes(); return n == 1 }, time.Second, time.Millisecond)
	_, found = f.q.fs.claim(ctx, f.prov.ID, 0, poll)
	assert.False(t, found)
	cancel()
	assert.ErrorIs(t, (<-done).err, context.Canceled)
}

func TestByeClearFailure(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	require.Equal(t, 200, f.post(t, "/provider/v1/hello", hello("old"), nil))
	_, err := f.st.DB.Exec(`CREATE TRIGGER fail_bye BEFORE UPDATE OF instance_id ON providers
		WHEN NEW.instance_id IS NULL BEGIN SELECT RAISE(ABORT, 'clear failed'); END`)
	require.NoError(t, err)
	require.Equal(t, 500, f.bye(t, "old"))
	p, err := f.st.Q.GetProvider(ctx, f.prov.ID)
	require.NoError(t, err)
	require.NotNil(t, p.InstanceID)
	assert.Equal(t, "old", *p.InstanceID)
	// Runner 发完 bye 就会退出，即使清库失败也不能再把活给它。
	assert.Equal(t, 409, f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "old"}, nil))
	_, err = f.st.DB.Exec(`DROP TRIGGER fail_bye`)
	require.NoError(t, err)
	h := hello("new")
	h.ReplacesInstanceIds = []string{"old"}
	require.Equal(t, 200, f.post(t, "/provider/v1/hello", h, nil))
	require.Equal(t, 204, f.bye(t, "new"))
	assert.Equal(t, 409, f.post(t, "/provider/v1/hello", hello("old"), nil))
}

// 申报的前任没有来得及 bye。即使新进程也已下线，迟到的前任请求也不能接管。
func TestReplacementFencesOldInstance(t *testing.T) {
	f := newFixture(t)
	require.Equal(t, 200, f.post(t, "/provider/v1/hello", hello("old"), nil))
	h := hello("new")
	h.ReplacesInstanceIds = []string{"old"}
	require.Equal(t, 200, f.post(t, "/provider/v1/hello", h, nil))
	require.Equal(t, 204, f.bye(t, "new"))
	assert.Equal(t, 409, f.post(t, "/provider/v1/hello", hello("old"), nil))
}

// 用同一时刻的记录验证总量按退出顺序淘汰，不因其它供应端恰好用了相同的编号而误伤。
func TestExitRetention(t *testing.T) {
	var q Queue
	b := &q.leases
	now := time.Now()
	retire := func(provider, id string) {
		g := b.gate(provider)
		g.mu.Lock()
		b.retireLocked(g, instanceKey{provider, id}, now)
		g.mu.Unlock()
	}
	retire("a", "oldest")
	retire("b", "oldest")
	for i := range maxExits - 2 {
		retire("a", strconv.Itoa(i))
	}
	require.True(t, b.exited(instanceKey{"a", "oldest"}, now))
	retire("a", "last")
	assert.False(t, b.exited(instanceKey{"a", "oldest"}, now))
	assert.True(t, b.exited(instanceKey{"b", "oldest"}, now))
	q.ForgetProvider("a")
	assert.False(t, b.exited(instanceKey{"a", "last"}, now))
	assert.True(t, b.exited(instanceKey{"b", "oldest"}, now.Add(exitRetention-time.Millisecond)))
	assert.False(t, b.exited(instanceKey{"b", "oldest"}, now.Add(exitRetention)))
	assert.Empty(t, b.exits)
	assert.Zero(t, b.order.Len())
}

// 控制面重建队列时保留数据库。没发 bye 的同一进程可以直接续租；其它实例仍须等满 45 秒。
func TestLeaseReconnectAfterRestart(t *testing.T) {
	f := newFixture(t)
	var clock atomic.Int64
	clock.Store(time.Now().UnixMilli())
	now := func() time.Time { return time.UnixMilli(clock.Load()) }
	f.q.Now = now
	require.Equal(t, 200, f.post(t, "/provider/v1/hello", hello("live"), nil))
	f.srv.Close()
	f.q = New(f.st)
	f.q.Now = now
	f.srv = httptest.NewServer(f.q.Handler())
	t.Cleanup(f.srv.Close)
	clock.Add(30_000)
	require.Equal(t, 204, f.post(t, "/provider/v1/jobs/claim", apigen.ProviderClaimRequest{InstanceID: "live"}, nil))
	clock.Add(44_000)
	assert.Equal(t, 409, f.post(t, "/provider/v1/hello", hello("next"), nil))
	clock.Add(1_000)
	assert.Equal(t, 200, f.post(t, "/provider/v1/hello", hello("next"), nil))
}
