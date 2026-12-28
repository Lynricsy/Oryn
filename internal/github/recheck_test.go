package github

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/github/githubtest"
)

// recheck 跑一轮定时核对，同时执行它放进任务队列的核对任务。
func (e *testEnv) recheck() {
	e.t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); e.s.recheckPulls(e.ctx) }()
	for {
		select {
		case job := <-e.s.jobs:
			job(e.ctx)
		case <-done:
			return
		}
	}
}

// mergeOnGitHub 在假服务上合并 PR #12（不发事件）。
func (e *testEnv) mergeOnGitHub() {
	e.fake.Lock()
	defer e.fake.Unlock()
	pr, now := e.fake.Pulls[0], e.clock.Now()
	pr.State, pr.MergedAt, pr.UpdatedAt = "closed", now, now
}

func mergedEvent() map[string]any {
	return prEvent("closed", 12, shaA, 0, func(pr map[string]any) {
		pr["state"], pr["merged"], pr["merged_at"] = "closed", true, "2026-12-24T04:58:22Z"
	})
}

// 合并的事件漏收：定时核对把 PR 改成已合并、线程标为已交付，通知只发一次。
func TestRecheckMissedMerge(t *testing.T) {
	e, _, th := rollupEnv(t)
	n := &stubNotifier{}
	e.s.n = n
	e.fake.SetRollup(shaA, "PENDING")
	e.deliver("pull_request", prEvent("opened", 12, shaA, 0, nil))
	e.mergeOnGitHub()

	e.recheck()
	assert.Equal(t, "open", e.pull(12).State, "刚合并：事件可能还在路上，先不更正")

	e.clock.Add(pullEventGrace + time.Second)
	e.fake.SetRollup(shaA, "FAILURE")
	e.fake.SetChecks(shaA, []githubtest.CheckRun{{Name: "build", Conclusion: "failure", URL: "https://ci.test/1"}}, nil)
	e.recheck()
	p := e.pull(12)
	assert.Equal(t, "merged", p.State)
	assert.NotNil(t, p.MergedAt)
	assert.Equal(t, "failure", deref(p.Checks))
	assert.Contains(t, e.th.shipped, th)
	assert.Len(t, n.posts, 1)
	e.s.flush(e.ctx)
	assert.Empty(t, e.delivered(), "已合并的 PR 不再把 CI 失败回流给线程")

	// 检查跑完、状态一致之后不再查
	e.fake.ResetCalls()
	e.recheck()
	assert.Empty(t, e.fake.CallsTo(http.MethodPost, "/graphql"))
	assert.Len(t, n.posts, 1)
}

// 合并后才跑完的检查：收到事件即更新；事件也漏收时由定时核对更新。
func TestChecksFinishAfterMerge(t *testing.T) {
	for _, lost := range []bool{false, true} {
		e, ft, _ := rollupEnv(t)
		e.fake.SetRollup(shaA, "PENDING")
		e.deliver("pull_request", prEvent("opened", 12, shaA, 0, nil))
		e.mergeOnGitHub()
		e.deliver("pull_request", mergedEvent())
		require.Equal(t, "pending", deref(e.pull(12).Checks))

		e.fake.SetRollup(shaA, "SUCCESS")
		if lost {
			e.recheck()
		} else {
			e.deliver("check_suite", checkSuiteEvent(shaA))
			require.Equal(t, 1, ft.count())
			ft.fire(0)
			e.drain()
		}
		assert.Equal(t, "success", deref(e.pull(12).Checks), "lost=%v", lost)
	}
}

// 推送后还没汇总过就合并：检查跑完的事件照样更新。
func TestChecksFinishAfterMergeWithoutRollup(t *testing.T) {
	e, ft, _ := rollupEnv(t)
	e.deliver("pull_request", prEvent("opened", 12, shaA, 0, nil))
	e.mergeOnGitHub()
	e.deliver("pull_request", mergedEvent())
	require.Nil(t, e.pull(12).Checks)
	e.fake.SetRollup(shaA, "SUCCESS")
	e.deliver("check_suite", checkSuiteEvent(shaA))
	require.Equal(t, 1, ft.count())
	ft.fire(0)
	e.drain()
	assert.Equal(t, "success", deref(e.pull(12).Checks))
}

// 迟到的旧事件：已合并的不会被改回打开；打开的 PR 被改回旧头提交后由定时核对更正。
func TestLateEvents(t *testing.T) {
	e, _, _ := rollupEnv(t)
	e.deliver("pull_request", prEvent("opened", 12, shaA, 0, nil))
	e.fake.Lock()
	e.fake.Pulls[0].HeadSHA = shaB
	e.fake.Unlock()
	e.fake.SetRollup(shaB, "SUCCESS")
	e.deliver("pull_request", prEvent("synchronize", 12, shaB, 0, nil))
	e.deliver("pull_request", prEvent("edited", 12, shaA, 0, nil))
	require.Equal(t, shaA, e.pull(12).HeadSha)
	e.clock.Add(pullEventGrace + time.Second)
	e.recheck()
	assert.Equal(t, shaB, e.pull(12).HeadSha)
	assert.Equal(t, "success", deref(e.pull(12).Checks))

	e.deliver("pull_request", mergedEvent())
	e.deliver("pull_request", prEvent("edited", 12, shaA, 0, nil))
	assert.Equal(t, "merged", e.pull(12).State)
}

// GraphQL 额度用尽（HTTP 200 带 RATE_LIMITED）时结束本轮，不再逐个请求。
func TestRecheckStopsWhenRateLimited(t *testing.T) {
	e, _, _ := rollupEnv(t)
	calls := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"data":null,"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`))
	}))
	defer up.Close()
	e.fake.AddPull(githubtest.Pull{Issue: githubtest.Issue{RepoID: 42, Number: 13, Title: "Second"}, HeadRef: "second", HeadSHA: shaA})
	e.deliver("pull_request", prEvent("opened", 12, shaA, 0, nil))
	e.deliver("pull_request", prEvent("opened", 13, shaA, 0, nil))
	e.s.cfg.APIURL = up.URL
	e.recheck()
	assert.Equal(t, 1, calls)
}
