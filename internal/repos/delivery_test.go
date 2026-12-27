package repos

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/github/ghhistory"
)

// deliveryGitHub 每页给 2 个 PR、全部运行；fail 不为空时第 fail 次请求起出错。
type deliveryGitHub struct {
	fakeGitHub
	mu    sync.Mutex
	pulls []ghhistory.Pull // 最近有动静的在前
	runs  []ghhistory.Run
	calls []string
	fail  int
}

func (f *deliveryGitHub) call(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	if f.fail > 0 && len(f.calls) >= f.fail {
		return limitedErr{}
	}
	return nil
}

func (f *deliveryGitHub) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

func (f *deliveryGitHub) MergedPulls(_ context.Context, _, after string) ([]ghhistory.Pull, string, bool, error) {
	at := 0
	_, _ = fmt.Sscan(after, &at)
	if err := f.call(fmt.Sprint("pulls ", at)); err != nil {
		return nil, "", true, err
	}
	end := min(at+2, len(f.pulls))
	next := ""
	if end < len(f.pulls) {
		next = fmt.Sprint(end)
	}
	return f.pulls[at:end], next, true, nil
}

func (f *deliveryGitHub) FinishedRuns(context.Context, string, int) ([]ghhistory.Run, bool, error) {
	out := slices.Clone(f.runs)
	for i := range out {
		out[i].Jobs = nil
	}
	return out, false, f.call("runs")
}

func (f *deliveryGitHub) RunJobs(_ context.Context, _ string, id int64) ([]ghhistory.Job, error) {
	i := slices.IndexFunc(f.runs, func(r ghhistory.Run) bool { return r.ID == id })
	return f.runs[i].Jobs, f.call(fmt.Sprint("jobs ", id))
}

func deliveryEnv(t *testing.T, gh *deliveryGitHub) (e *testEnv, pid string, settled func(retry bool) apigen.ProjectRepoDelivery) {
	e = newTestEnv(t, nil, nil, gh)
	historyRepo(t, e.fake.BarePath("acme/widgets"))
	pid = e.project(t, "https://github.com/acme/widgets")
	e.settle(t, pid)
	return e, pid, func(retry bool) apigen.ProjectRepoDelivery {
		t.Helper()
		_, err := e.svc.Delivery(context.Background(), pid, retry)
		require.NoError(t, err)
		d := e.svc.deliveryOf(e.svc.dir(pid))
		require.Eventually(t, func() bool {
			d.mu.Lock()
			defer d.mu.Unlock()
			return !d.running
		}, 10*time.Second, 5*time.Millisecond)
		out, err := e.svc.Delivery(context.Background(), pid, false)
		require.NoError(t, err)
		return out
	}
}

// 第一次取全，之后只补新的；重启后接着用存下的，不重取。
func TestDeliveryIncremental(t *testing.T) {
	now := time.Now().UnixMilli()
	pull := func(n int, ago time.Duration) ghhistory.Pull {
		at := now - ago.Milliseconds()
		return ghhistory.Pull{Number: n, Branch: fmt.Sprint("b", n), First: at - 9000, Pushed: at - 5000, Checked: at - 2000, Merged: at}
	}
	run := func(id int64) ghhistory.Run {
		return ghhistory.Run{ID: id, Attempt: 1, At: now + id, Jobs: []ghhistory.Job{{Name: "web", Attempt: 1, Seconds: 9}}}
	}
	gh := &deliveryGitHub{
		pulls: []ghhistory.Pull{pull(5, time.Hour), pull(4, 2*time.Hour), pull(3, 3*time.Hour), pull(2, 4*time.Hour), pull(1, deliverySpan+time.Hour)},
		runs:  []ghhistory.Run{run(2), run(1)},
	}
	e, pid, settled := deliveryEnv(t, gh)
	got := settled(false)
	assert.False(t, got.Pending)
	assert.Nil(t, got.Issue)
	assert.Equal(t, 2, got.Runs)
	numbers := []int{}
	for _, p := range got.Pulls {
		numbers = append(numbers, p.Number)
	}
	assert.Equal(t, []int{5, 4, 3, 2}, numbers, "半年前的不列")
	assert.Equal(t, apigen.ProjectRepoDeliveryPull{Number: 5, FirstCommitAt: gh.pulls[0].First, LastCommitAt: gh.pulls[0].Pushed, CheckedAt: gh.pulls[0].Checked, MergedAt: gh.pulls[0].Merged}, got.Pulls[0])
	assert.ElementsMatch(t, []string{"pulls 0", "pulls 2", "pulls 4", "runs", "jobs 2", "jobs 1"}, gh.take())

	settled(false)
	assert.Empty(t, gh.take(), "10 分钟内不再问")

	// 重启：读回存下的；多了一个 PR，一次运行重跑过
	e.svc.deliveries = map[string]*deliveryState{}
	gh.pulls = append([]ghhistory.Pull{pull(6, time.Minute)}, gh.pulls...)
	gh.runs[1].Attempt = 2
	first, err := e.svc.Delivery(context.Background(), pid, false)
	require.NoError(t, err)
	assert.False(t, first.Pending)
	assert.Len(t, first.Pulls, 4, "先给存着的")
	assert.Len(t, settled(false).Pulls, 5)
	assert.ElementsMatch(t, []string{"pulls 0", "pulls 2", "runs", "jobs 1"}, gh.take(), "第二页都存过，不再往前")
}

// 第一次取到一半被限流：写明原因、留着已取到的；重试时从头走一遍，不会因为第一页都存过就停下。
func TestDeliveryResumesAfterFailure(t *testing.T) {
	now := time.Now().UnixMilli()
	gh := &deliveryGitHub{fail: 2}
	for i := range 5 {
		gh.pulls = append(gh.pulls, ghhistory.Pull{Number: 9 - i, First: now - 10, Pushed: now - 5, Merged: now - int64(i)})
	}
	e, pid, settled := deliveryEnv(t, gh)
	got := settled(false)
	require.NotNil(t, got.Issue)
	assert.Equal(t, apigen.RepoPullsRateLimited, got.Issue.Reason)
	assert.Nil(t, got.Issue.At)
	assert.Len(t, got.Pulls, 2)

	gh.mu.Lock()
	gh.fail, gh.calls = 0, nil
	gh.mu.Unlock()
	_, err := e.svc.Delivery(context.Background(), pid, false)
	require.NoError(t, err)
	assert.Empty(t, gh.take(), "刚失败过，不马上再问")
	got = settled(true)
	assert.Nil(t, got.Issue)
	assert.Len(t, got.Pulls, 5)
}

// 提交时间可能晚于合入（变基），检查可能在最后一个提交之前就跑完：几个时刻不倒退。
func TestDeliveryPullOrder(t *testing.T) {
	assert.Equal(t, apigen.ProjectRepoDeliveryPull{Number: 1, FirstCommitAt: 50, LastCommitAt: 50, CheckedAt: 50, MergedAt: 50},
		deliveryPull(ghhistory.Pull{Number: 1, First: 80, Pushed: 90, Checked: 60, Merged: 50}))
	assert.Equal(t, apigen.ProjectRepoDeliveryPull{Number: 1, FirstCommitAt: 10, LastCommitAt: 30, CheckedAt: 30, MergedAt: 50},
		deliveryPull(ghhistory.Pull{Number: 1, First: 10, Pushed: 30, Merged: 50}))
}

// 一次运行算一次：重跑过的看失败过没有、最后过没过，耗时取最长的；次数太少和没展开的矩阵名不列。
func TestCheckStats(t *testing.T) {
	var runs []ghhistory.Run
	for i := range checkMin {
		r := ghhistory.Run{ID: int64(i), Branch: fmt.Sprint("b", i), At: 50, Jobs: []ghhistory.Job{{Name: "web", Attempt: 1, Seconds: 100 + i}, {Name: "${{ matrix.x }}", Attempt: 1, Failed: true}}}
		switch i {
		case 0: // 重跑就过
			r.Jobs = append(r.Jobs, ghhistory.Job{Name: "web", Attempt: 2, Seconds: 5})
			r.Jobs[0].Failed = true
		case 1: // 一直没过
			r.Jobs[0].Failed = true
		case 2:
			r.Jobs = append(r.Jobs, ghhistory.Job{Name: "rare", Attempt: 1, Failed: true})
		}
		runs = append(runs, r)
	}
	// 同名分支用过三次：算到运行之后最早合入的那个；b1 的 PR 在运行之前就合了，不是它
	pulls := map[int]ghhistory.Pull{
		3: {Number: 3, Branch: "b0", Merged: 40}, 8: {Number: 8, Branch: "b0", Merged: 60}, 9: {Number: 9, Branch: "b0", Merged: 90}, 4: {Number: 4, Branch: "b1", Merged: 45},
	}
	assert.Equal(t, []apigen.ProjectRepoCheckStat{{
		Name: "web", Runs: checkMin, Failed: 2, Flaky: 1, FastSeconds: 102, TypicalSeconds: 109, SlowSeconds: 118, FailedPulls: []int{8},
	}}, checkStats(runs, pulls))
}

// 完整取过之后，又有一轮只补上第一页就被限流：下一轮（包括重启后）要继续往后补，不能因为第一页都存过就停下。
func TestDeliveryRefillsAfterPartialRound(t *testing.T) {
	now := time.Now().UnixMilli()
	pull := func(n int) ghhistory.Pull {
		return ghhistory.Pull{Number: n, First: now - 10, Pushed: now - 5, Merged: now - 1}
	}
	for _, restart := range []bool{false, true} {
		gh := &deliveryGitHub{pulls: []ghhistory.Pull{pull(1)}}
		e, _, settled := deliveryEnv(t, gh)
		require.Len(t, settled(false).Pulls, 1)

		gh.mu.Lock()
		gh.pulls, gh.calls, gh.fail = []ghhistory.Pull{pull(5), pull(4), pull(3), pull(2), pull(1)}, nil, 2
		gh.mu.Unlock()
		e.clock.Advance(deliveryTTL)
		got := settled(false)
		require.NotNil(t, got.Issue)
		require.Len(t, got.Pulls, 3)

		gh.mu.Lock()
		gh.fail = 0
		gh.mu.Unlock()
		if restart {
			e.svc.deliveries = map[string]*deliveryState{}
		}
		assert.Len(t, settled(true).Pulls, 5)
	}
}

// 项目换成另一个仓库：原来那个的 PR 与检查不再显示，在途的那一轮也不会写进新镜像。
func TestDeliveryForgetsOldRepo(t *testing.T) {
	now := time.Now().UnixMilli()
	gh := &deliveryGitHub{pulls: []ghhistory.Pull{{Number: 1, First: now - 10, Pushed: now - 5, Merged: now - 1}}}
	e, pid, settled := deliveryEnv(t, gh)
	require.Len(t, settled(false).Pulls, 1)
	dir := e.svc.dir(pid)
	old := e.svc.deliveryOf(dir)
	require.NoError(t, e.svc.dropMirror(context.Background(), pid))
	require.NoError(t, os.MkdirAll(dir, 0o700))
	assert.False(t, old.put(dir, []deliveryLine{{Pull: &ghhistory.Pull{Number: 2}}}))
	assert.NoFileExists(t, filepath.Join(dir, deliveryFileName))
	assert.Empty(t, e.svc.deliveryOf(dir).pulls)
}
