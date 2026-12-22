package github

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/github/githubtest"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// ghCalls 是假 GitHub 至今收到的请求数。
func (e *testEnv) ghCalls() int {
	e.fake.Lock()
	defer e.fake.Unlock()
	return len(e.fake.Calls)
}

type ciResult struct {
	res apigen.LinkCtlGithubCallResult
	err error
}

// ciPollAsync 发起一次长轮询，等它登记计时器后返回该计时器的序号与结果通道。
func (e *testEnv) ciPollAsync(ft *fakeAfter, th, since string, seconds int) (int, chan ciResult) {
	e.t.Helper()
	n := ft.count()
	done := make(chan ciResult, 1)
	go func() {
		res, err := e.ciCall(th, "github_ci_status", map[string]any{"waitSeconds": seconds, "since": since})
		done <- ciResult{res, err}
	}()
	require.Eventually(e.t, func() bool { return ft.count() > n || len(done) > 0 }, 5*time.Second, time.Millisecond, "没有登记计时器")
	if ft.count() <= n {
		o := <-done
		e.t.Fatalf("长轮询没有等待就返回：%v %v", o.res.Details, o.err)
	}
	return n, done
}

func (e *testEnv) waitTimer(ft *fakeAfter, n int) {
	e.t.Helper()
	require.Eventually(e.t, func() bool { return ft.count() > n }, 5*time.Second, time.Millisecond, "没有登记计时器")
}

// elapse 让第 n 个计时器到点。
func (e *testEnv) elapse(ft *fakeAfter, n int) time.Duration {
	ft.mu.Lock()
	d := ft.delays[n]
	ft.mu.Unlock()
	e.clock.Add(d)
	ft.fire(n)
	return d
}

func (e *testEnv) ciDone(done chan ciResult) apigen.LinkCtlGithubCallResult {
	e.t.Helper()
	select {
	case o := <-done:
		require.NoError(e.t, o.err)
		return o.res
	case <-time.After(5 * time.Second):
		e.t.Fatal("长轮询没有返回")
		return apigen.LinkCtlGithubCallResult{}
	}
}

// 反复重开长轮询不产生请求，只有到了兜底时刻才现查一次；现查带 ETag，没变化的接口都回 304（不计额度）。
func TestCIPollReopenDoesNotFetch(t *testing.T) {
	e, ft, th := ciEnv(t)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 1, Name: "build", Status: "in_progress"}}, nil)
	v := e.ciStatus(th, map[string]any{}).Details["version"].(string)
	base := e.ghCalls()

	for range 2 {
		n, done := e.ciPollAsync(ft, th, v, 45)
		assert.Equal(t, 45*time.Second, e.elapse(ft, n))
		assert.Equal(t, v, e.ciDone(done).Details["version"])
	}
	assert.Equal(t, base, e.ghCalls(), "90 秒内重开两次长轮询不应请求 GitHub")

	n, done := e.ciPollAsync(ft, th, v, 45)
	assert.Equal(t, ciPollInterval-90*time.Second, e.elapse(ft, n), "兜底时刻跨调用保留")
	e.waitTimer(ft, n+1)
	assert.Equal(t, base+4, e.ghCalls())
	e.fake.Lock()
	assert.Equal(t, 4, e.fake.NotModified)
	e.fake.Unlock()
	e.elapse(ft, n+1)
	assert.Equal(t, v, e.ciDone(done).Details["version"])
	assert.Equal(t, base+4, e.ghCalls(), "截止时不再多查一次")
}

// 两个线程等同一个 PR：到兜底时刻只现查一次，两边都拿到新的现状。
func TestCIPollSharedAcrossThreads(t *testing.T) {
	e, ft, th := ciEnv(t)
	row, err := e.st.Q.GetThread(e.ctx, th)
	require.NoError(t, err)
	th2 := e.thread(*row.ProjectID, 0)
	_, err = e.st.Q.LinkThreadPull(e.ctx, db.LinkThreadPullParams{ThreadID: th2, RepoID: 42, Number: 12, LinkedAt: 1})
	require.NoError(t, err)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 1, Name: "build", Status: "in_progress"}}, nil)
	v := e.ciStatus(th, map[string]any{}).Details["version"].(string)
	e.clock.Add(ciPollInterval - 10*time.Second)
	base := e.ghCalls()

	n1, done1 := e.ciPollAsync(ft, th, v, 45)
	n2, done2 := e.ciPollAsync(ft, th2, v, 45)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 1, Name: "build", Conclusion: "success"}}, nil)
	assert.Equal(t, 10*time.Second, e.elapse(ft, n1))
	ft.fire(n2)
	assert.Equal(t, "success", e.ciDone(done1).Details["state"])
	assert.Equal(t, "success", e.ciDone(done2).Details["state"])
	assert.Equal(t, base+4, e.ghCalls())
}

// 两次长轮询之间到达的事件不丢：下一次调用立即现查；事件触发的现查之后隔 ciRecheckInterval 再确认一次。
// 不带 since 与 final 的调用总是现查，不受共享现状影响。
func TestCIStatusFreshness(t *testing.T) {
	e, ft, th := ciEnv(t)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 1, Name: "a", Status: "in_progress"}, {ID: 2, Name: "b", Status: "in_progress"}}, nil)
	v := e.ciStatus(th, map[string]any{}).Details["version"].(string)

	e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 1, Name: "a", Conclusion: "success"}, {ID: 2, Name: "b", Status: "in_progress"}}, nil)
	assert.Equal(t, v, e.ciStatus(th, map[string]any{"since": v}).Details["version"], "没有事件时用共享现状")
	e.deliver("check_suite", checkSuiteEvent(shaA))
	v2 := e.ciStatus(th, map[string]any{"since": v}).Details["version"].(string)
	assert.NotEqual(t, v, v2)
	n, done := e.ciPollAsync(ft, th, v2, 45)
	ft.mu.Lock()
	assert.Equal(t, ciRecheckInterval, ft.delays[n])
	ft.mu.Unlock()

	e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 1, Name: "a", Conclusion: "success"}, {ID: 2, Name: "b", Conclusion: "failure"}}, nil)
	assert.Equal(t, "failure", e.ciStatus(th, map[string]any{"final": true, "head": shaA}).Details["state"])
	e.elapse(ft, n)
	assert.Equal(t, "failure", e.ciDone(done).Details["state"], "等待者用上别的调用查到的现状")

	e.fake.SetChecks(shaA, nil, nil)
	assert.Equal(t, "none", e.ciStatus(th, map[string]any{}).Details["state"])
}

// PR 关闭时由 pull_request 事件唤醒长轮询，不必等兜底现查。
func TestCIPollWakesOnPullEvent(t *testing.T) {
	e, ft, th := ciEnv(t)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 1, Name: "build", Status: "in_progress"}}, nil)
	v := e.ciStatus(th, map[string]any{}).Details["version"].(string)
	_, done := e.ciPollAsync(ft, th, v, 45)
	e.fake.Lock()
	e.fake.Pulls[0].State = "closed"
	e.fake.Unlock()
	e.deliver("pull_request", prEvent("closed", 12, shaA, 0, func(pr map[string]any) { pr["state"] = "closed" }))
	assert.Equal(t, "closed", e.ciDone(done).Details["prState"])
}

// 额度用尽：回 github_rate_limited 并带恢复时刻，恢复之前的调用不再请求 GitHub；恢复后照常。
func TestCIStatusRateLimited(t *testing.T) {
	e, _, th := ciEnv(t)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 1, Name: "build", Status: "in_progress"}}, nil)
	v := e.ciStatus(th, map[string]any{}).Details["version"].(string)
	until := e.clock.Now().Add(19 * time.Minute).Truncate(time.Second)
	e.fake.Lock()
	e.fake.ExhaustedUntil = until
	e.fake.Unlock()
	e.clock.Add(ciPollInterval)
	base := e.ghCalls()

	for _, params := range []map[string]any{{"since": v, "waitSeconds": 45}, {}, {"final": true, "head": shaA}} {
		_, err := e.ciCall(th, "github_ci_status", params)
		var ge *Error
		require.ErrorAs(t, err, &ge)
		assert.Equal(t, codeRateLimited, ge.CtlError().Code)
		assert.Equal(t, until.UnixMilli(), ge.CtlError().RetryAt)
	}
	assert.Equal(t, base+1, e.ghCalls(), "恢复之前只有第一次请求")
	assert.Empty(t, e.seenKeys(th))

	e.fake.Lock()
	e.fake.ExhaustedUntil = time.Time{}
	e.fake.Unlock()
	e.clock.Add(until.Sub(e.clock.Now()))
	assert.Equal(t, v, e.ciStatus(th, map[string]any{"since": v}).Details["version"])
	assert.Equal(t, base+5, e.ghCalls())
}

// 限流的识别与恢复时刻：Retry-After 优先，其次额度为 0 时的重置时刻，都没有时等一分钟；普通 403 不算限流。
func TestClassifyRateLimit(t *testing.T) {
	now := time.Unix(1_797_909_000, 0)
	for name, c := range map[string]struct {
		status int
		header map[string]string
		msg    string
		want   time.Duration // 0 = 不是限流
	}{
		"额度用尽":     {403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1797910155"}, "API rate limit exceeded for user ID 1.", 1155 * time.Second},
		"次级限流":     {403, map[string]string{"Retry-After": "30", "X-RateLimit-Remaining": "4000"}, "You have exceeded a secondary rate limit.", 30 * time.Second},
		"次级限流没给时刻": {403, map[string]string{"X-RateLimit-Remaining": "4000", "X-RateLimit-Reset": "1797910155"}, "You have exceeded a secondary rate limit.", time.Minute},
		"429":      {429, nil, "Too Many Requests", time.Minute},
		"没有权限":     {403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1797910155"}, "Resource not accessible by integration", 0},
	} {
		t.Run(name, func(t *testing.T) {
			h := http.Header{}
			for k, v := range c.header {
				h.Set(k, v)
			}
			ge := classify(now, c.status, h, c.msg)
			if c.want == 0 {
				assert.Equal(t, kindUpstream, ge.Kind)
				return
			}
			assert.Equal(t, kindRateLimited, ge.Kind)
			assert.Equal(t, now.Add(c.want), ge.RetryAt)
			assert.True(t, retryable(ge))
		})
	}
}
