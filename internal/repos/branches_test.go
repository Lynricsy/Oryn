package repos

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

type limitedErr struct{}

func (limitedErr) Error() string     { return "rate limited" }
func (limitedErr) RateLimited() bool { return true }

func TestPullsReason(t *testing.T) {
	for want, err := range map[apigen.ProjectRepoPullsIssueReason]error{
		apigen.RepoPullsRateLimited: fmt.Errorf("x: %w", limitedErr{}),
		apigen.RepoPullsTimeout:     fmt.Errorf("x: %w", context.DeadlineExceeded),
		apigen.RepoPullsUnreachable: errors.New("connection refused"),
	} {
		assert.Equal(t, want, pullsReason(err))
	}
}

func TestBranches(t *testing.T) {
	var fail atomic.Bool
	live := atomic.Pointer[map[string]apigen.ProjectRepoPull]{}
	live.Store(&map[string]apigen.ProjectRepoPull{"work": {Number: 12, Title: "feat: 新的", State: apigen.RepoPullOpen, URL: "https://github.com/acme/widgets/pull/12"}})
	e := newTestEnv(t, nil, nil, fakeGitHub{branches: func() (map[string]apigen.ProjectRepoPull, error) {
		if fail.Load() {
			return nil, limitedErr{}
		}
		return *live.Load(), nil
	}})
	bare := e.fake.BarePath("acme/widgets")
	sha := historyRepo(t, bare)
	// work 从 squash 分出再加两个提交；feat 早已并入
	tip := sha["squash"]
	for i := range 2 {
		tip = strings.TrimSpace(gitCmd(t, bare, "commit-tree", tip+"^{tree}", "-p", tip, "-m", fmt.Sprintf("feat: w%d", i)))
	}
	gitCmd(t, bare, "branch", "-f", "work", tip)
	gitCmd(t, bare, "branch", "-f", "feat", sha["f2"])
	gitCmd(t, bare, "branch", "-f", "assets", strings.TrimSpace(gitCmd(t, bare, "commit-tree", tip+"^{tree}", "-m", "另起一段历史")))
	pid := e.project(t, "https://github.com/acme/widgets")
	thread := e.thread(t, pid)
	e.exec(t, `UPDATE projects SET github_repo_id = 42 WHERE id = ?`, pid)
	e.exec(t, `INSERT INTO thread_pulls (thread_id, repo_id, number, linked_at) VALUES (?, 42, 12, 1)`, thread)
	for _, p := range []string{"3, '旧的', 'closed'", "12, 'feat: 存着的', 'open'"} {
		e.exec(t, `INSERT INTO github_pulls (repo_id, repo_full_name, draft, same_repo, head_ref, head_sha, base_ref, author_login, html_url, updated_at, checks, number, title, state)
			VALUES (42, 'acme/widgets', 0, 1, 'work', 'x', 'main', 'fox', 'https://github.com/acme/widgets/pull/12', 1, 'success', `+p+`)`)
	}
	e.settle(t, pid)
	ctx := context.Background()

	get := func() (apigen.ProjectRepoBranchList, map[string]apigen.ProjectRepoBranch) {
		t.Helper()
		out, err := e.svc.Branches(ctx, pid, false)
		require.NoError(t, err)
		m := map[string]apigen.ProjectRepoBranch{}
		for _, b := range out.Branches {
			m[b.Name] = b
		}
		return out, m
	}
	out, by := get()
	assert.Equal(t, apigen.RepoPullLive, out.Pulls)
	assert.True(t, out.Branches[0].Default)
	assert.Equal(t, "main", out.Branches[0].Name)
	assert.Equal(t, sha["M2"], out.BaseCommit)
	assert.Equal(t, "feat: 加上 c", *out.Branches[0].Commit.Title)
	assert.Nil(t, by["assets"].Ahead, "没有共同历史：不写多几个少几个")
	assert.Nil(t, by["assets"].Behind)
	delete(by, "assets")
	for name, b := range by { // 与 git 自己数的一致
		want := strings.Fields(gitCmd(t, bare, "rev-list", "--left-right", "--count", "main..."+name))
		assert.Equal(t, want, []string{fmt.Sprint(*b.Behind), fmt.Sprint(*b.Ahead)}, name)
	}
	assert.Equal(t, 2, *by["work"].Ahead)
	assert.Zero(t, *by["feat"].Ahead)
	assert.Equal(t, 12, by["work"].Pull.Number)
	assert.Equal(t, thread, by["work"].Commit.Thread.ID, "线程取自这个分支的 PR")
	assert.Nil(t, by["feat"].Pull)

	// 过期后先给旧的，后台查到变化再换
	live.Store(&map[string]apigen.ProjectRepoPull{"work": {Number: 12, Title: "feat: 新的", State: apigen.RepoPullMerged}})
	e.clock.Advance(pullsTTL + time.Second)
	_, by = get()
	assert.Equal(t, apigen.RepoPullOpen, by["work"].Pull.State)
	require.Eventually(t, func() bool { _, by := get(); return by["work"].Pull.State == apigen.RepoPullMerged }, 5*time.Second, 20*time.Millisecond)

	// 之后问不到：仍用查到过的，并标明不是最新
	fail.Store(true)
	e.clock.Advance(pullsTTL + time.Second)
	require.Eventually(t, func() bool { out, _ = get(); return out.Pulls == apigen.RepoPullStored }, 5*time.Second, 20*time.Millisecond)
	_, by = get()
	assert.Equal(t, apigen.RepoPullMerged, by["work"].Pull.State)
	assert.Equal(t, apigen.RepoPullsRateLimited, out.PullsIssue.Reason)
	assert.Less(t, *out.PullsIssue.At, e.clock.Now().UnixMilli(), "写的是查到这些状态的时刻，不是失败的时刻")

	// 手动重试不等失败后的间隔
	fail.Store(false)
	out, err := e.svc.Branches(ctx, pid, true)
	require.NoError(t, err)
	assert.Equal(t, apigen.RepoPullLive, out.Pulls)
	assert.Nil(t, out.PullsIssue)
	fail.Store(true)

	// 从没查到过时用库里存的，同一分支取编号最大的
	e.svc.pullsMu.Lock()
	clear(e.svc.pullsCache)
	e.svc.pullsMu.Unlock()
	out, by = get()
	assert.Equal(t, apigen.RepoPullStored, out.Pulls)
	assert.Equal(t, "feat: 存着的", by["work"].Pull.Title)
	assert.Equal(t, apigen.RepoChecksSuccess, by["work"].Pull.Checks.State)
	assert.Nil(t, by["work"].Pull.Checks.Passed)
	assert.EqualValues(t, 1, *out.PullsIssue.At)
}

// GitHub 答得慢：先回库里的，不让页面干等；答完再通知。
func TestBranchesSlowGitHub(t *testing.T) {
	answer := make(chan struct{})
	e := newTestEnv(t, nil, nil, fakeGitHub{branches: func() (map[string]apigen.ProjectRepoPull, error) {
		<-answer
		return map[string]apigen.ProjectRepoPull{}, nil
	}})
	historyRepo(t, e.fake.BarePath("acme/widgets"))
	pid := e.project(t, "https://github.com/acme/widgets")
	e.settle(t, pid)
	out, err := e.svc.Branches(context.Background(), pid, false)
	require.NoError(t, err)
	assert.Equal(t, apigen.RepoPullPending, out.Pulls)
	assert.NotEmpty(t, out.Branches)
	close(answer)
	require.Eventually(t, func() bool {
		out, err := e.svc.Branches(context.Background(), pid, false)
		return err == nil && out.Pulls == apigen.RepoPullLive
	}, 5*time.Second, 20*time.Millisecond)
}
