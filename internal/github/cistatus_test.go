package github

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/github/githubtest"
)

// ciEnv 是 rollupEnv 加上 PR #12 关联到线程之后的环境。
func ciEnv(t *testing.T) (*testEnv, *fakeAfter, string) {
	e, ft, th := rollupEnv(t)
	e.deliver("pull_request", prEvent("opened", 12, shaA, 0, nil))
	require.Equal(t, []int64{12}, e.links(th))
	return e, ft, th
}

func (e *testEnv) ciCall(th, tool string, params map[string]any) (apigen.LinkCtlGithubCallResult, error) {
	return e.s.Call(e.ctx, "orb-1", th, apigen.LinkCtlGithubCallParams{ThreadID: th, Tool: tool, Params: params})
}

// ciStatus 调 github_ci_status 并要求成功。
func (e *testEnv) ciStatus(th string, params map[string]any) apigen.LinkCtlGithubCallResult {
	e.t.Helper()
	res, err := e.ciCall(th, "github_ci_status", params)
	require.NoError(e.t, err)
	return res
}

func checkIDs(d map[string]any) []string {
	var out []string
	for _, c := range d["checks"].([]any) {
		out = append(out, c.(map[string]any)["id"].(string))
	}
	return out
}

// 检查运行与提交状态映射成 CICheck：失败 → 运行中 → 排队 → 其余，同组按名称；计数与总体状态；未给 number 时取唯一打开的 PR。
// version 在现状不变时不变，任一检查的状态变化时改变。
func TestCIStatusMapping(t *testing.T) {
	e, _, th := ciEnv(t)
	started := time.Date(2026, 12, 7, 8, 0, 0, 0, time.UTC)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{
		{ID: 11, Name: "test", Status: "in_progress", App: "github-actions", StartedAt: started, URL: "https://ci.test/11"},
		{ID: 12, Name: "build", Conclusion: "failure", App: "github-actions", StartedAt: started, CompletedAt: started.Add(time.Minute)},
		{ID: 13, Name: "lint", Conclusion: "success"},
		{ID: 14, Name: "docs", Status: "queued"},
		{ID: 15, Name: "e2e", Conclusion: "skipped"},
		{ID: 16, Name: "bench", Conclusion: "neutral"},
	}, []githubtest.CommitStatus{
		{ID: 21, Context: "ci/legacy", State: "pending"},
		{ID: 22, Context: "deploy", State: "error", URL: "https://deploy.test/22"},
	})

	res := e.ciStatus(th, map[string]any{})
	d := res.Details
	assert.Equal(t, "Acme/Widgets", d["repo"])
	assert.EqualValues(t, 12, d["number"])
	assert.Equal(t, "Fix login", d["title"])
	assert.Equal(t, shaA, d["headSha"])
	assert.Equal(t, "open", d["prState"])
	assert.Equal(t, "failure", d["state"])
	assert.Equal(t, []string{"check_run:12", "status:22", "status:21", "check_run:11", "check_run:14", "check_run:16", "check_run:15", "check_run:13"}, checkIDs(d))
	assert.Equal(t, map[string]any{
		"total": 8.0, "queued": 1.0, "inProgress": 2.0, "success": 1.0, "failure": 2.0, "skipped": 1.0, "neutral": 1.0,
	}, d["counts"])
	checks := d["checks"].([]any)
	assert.Equal(t, map[string]any{
		"id": "check_run:12", "name": "build", "status": "completed", "conclusion": "failure", "url": "",
		"startedAt": float64(started.UnixMilli()), "completedAt": float64(started.Add(time.Minute).UnixMilli()),
	}, checks[0])
	assert.Equal(t, map[string]any{"id": "status:22", "name": "deploy", "status": "completed", "conclusion": "error", "url": "https://deploy.test/22"}, checks[1])
	assert.Equal(t, map[string]any{"id": "status:21", "name": "ci/legacy", "status": "in_progress", "url": ""}, checks[2])
	assert.NotContains(t, d, "failures", "非 final 不取日志")
	assert.Contains(t, res.Text, "Acme/Widgets#12 \"Fix login\" (open) at a1a1a1a: CI failure — 2 failed, 2 in progress, 1 queued")
	assert.Contains(t, res.Text, "- [check_run:12] build (failure)")
	assert.Contains(t, res.Text, "In progress: ci/legacy, test")
	assert.Empty(t, e.seenKeys(th), "非 final 不记入已知集合")

	v := d["version"].(string)
	assert.Equal(t, v, e.ciStatus(th, map[string]any{"number": 12}).Details["version"])
	e.fake.SetChecks(shaA, []githubtest.CheckRun{
		{ID: 11, Name: "test", Conclusion: "success", App: "github-actions"},
		{ID: 12, Name: "build", Conclusion: "failure", App: "github-actions"},
		{ID: 13, Name: "lint", Conclusion: "success"},
		{ID: 14, Name: "docs", Status: "queued"},
		{ID: 15, Name: "e2e", Conclusion: "skipped"},
		{ID: 16, Name: "bench", Conclusion: "neutral"},
	}, []githubtest.CommitStatus{
		{ID: 21, Context: "ci/legacy", State: "pending"},
		{ID: 22, Context: "deploy", State: "error", URL: "https://deploy.test/22"},
	})
	assert.NotEqual(t, v, e.ciStatus(th, map[string]any{}).Details["version"])

	// 还没有任何检查
	e.fake.SetChecks(shaA, nil, nil)
	d = e.ciStatus(th, map[string]any{}).Details
	assert.Equal(t, "none", d["state"])
	assert.Equal(t, []any{}, d["checks"])
}

// 长轮询：since 等于当前 version 时等待；轮询计时器到点但现状没变时继续等，收到该头提交的 CI 事件时提前重查并返回。
func TestCIStatusLongPollWakesOnEvent(t *testing.T) {
	e, ft, th := ciEnv(t)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 1, Name: "build", Status: "in_progress"}}, nil)
	v := e.ciStatus(th, map[string]any{}).Details["version"].(string)

	type out struct {
		res apigen.LinkCtlGithubCallResult
		err error
	}
	done := make(chan out, 1)
	go func() {
		res, err := e.ciCall(th, "github_ci_status", map[string]any{"waitSeconds": 50, "since": v})
		done <- out{res, err}
	}()
	require.Eventually(t, func() bool { return ft.count() == 1 }, 5*time.Second, time.Millisecond, "等待中登记一个轮询计时器")
	assert.Equal(t, ciPollInterval, ft.delays[0])
	calls := len(e.fake.CallsTo("GET", "/repos/Acme/Widgets/commits/"+shaA+"/check-runs"))

	// 计时器到点、现状没变：现查一次后继续等
	ft.fire(0)
	require.Eventually(t, func() bool { return ft.count() == 2 }, 5*time.Second, time.Millisecond)
	assert.Len(t, e.fake.CallsTo("GET", "/repos/Acme/Widgets/commits/"+shaA+"/check-runs"), calls+1)
	select {
	case o := <-done:
		t.Fatalf("现状没变时不应返回：%+v", o)
	default:
	}

	// 别的提交的 CI 事件不唤醒：不会多出一次现查
	e.deliver("check_suite", checkSuiteEvent(shaB))
	time.Sleep(50 * time.Millisecond)
	assert.Len(t, e.fake.CallsTo("GET", "/repos/Acme/Widgets/commits/"+shaA+"/check-runs"), calls+1, "别的提交的事件不应触发现查")
	select {
	case o := <-done:
		t.Fatalf("别的提交的事件不应让长轮询返回：%+v", o)
	default:
	}

	// CI 事件到达：立即重查并返回新的现状（不等计时器）
	e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 1, Name: "build", Conclusion: "failure"}}, nil)
	e.deliver("check_suite", checkSuiteEvent(shaA))
	select {
	case o := <-done:
		require.NoError(t, o.err)
		assert.NotEqual(t, v, o.res.Details["version"])
		assert.Equal(t, "failure", o.res.Details["state"])
	case <-time.After(5 * time.Second):
		t.Fatal("CI 事件没有唤醒长轮询")
	}
	e.s.mu.Lock()
	assert.Empty(t, e.s.ciWaiters, "返回后注销")
	e.s.mu.Unlock()

	// version 已不同时不等待
	res := e.ciStatus(th, map[string]any{"waitSeconds": 50, "since": v})
	assert.NotEqual(t, v, res.Details["version"])

	_, err := e.ciCall(th, "github_ci_status", map[string]any{"waitSeconds": 51})
	assert.Equal(t, codeInvalidParams, codeOf(err))
}

// final：失败项附日志尾（Actions job，末尾 80 行）；返回的已完成失败运行记入已知集合（wait），之后的 CI 回流不再列出它们，
// 只回流新的失败运行。
func TestCIStatusFinalMarksSeen(t *testing.T) {
	e, _, th := ciEnv(t)
	var log strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&log, "2026-12-07T08:00:00.0000000Z line %d\n", i)
	}
	e.fake.AddJob(githubtest.WorkflowJob{ID: 31, RepoID: 42, Name: "build", Conclusion: "failure", Log: log.String()})
	e.fake.SetChecks(shaA, []githubtest.CheckRun{
		{ID: 31, Name: "build", Conclusion: "failure", App: "github-actions", URL: "https://ci.test/31"},
		{ID: 32, Name: "lint", Conclusion: "timed_out", URL: "https://ci.test/32"},
		{ID: 33, Name: "test", Conclusion: "success"},
		{ID: 34, Name: "e2e", Status: "in_progress"},
	}, nil)

	// 等待方钉住的头提交与现查到的不符（期间有新 push）或没带 head：照常返回失败，但不记为线程已看到
	stale := e.ciStatus(th, map[string]any{"final": true, "head": shaB})
	require.Len(t, stale.Details["failures"].([]any), 2)
	e.ciStatus(th, map[string]any{"final": true})
	assert.Empty(t, e.seenKeys(th), "头提交不符或没带 head 时不记入已知集合")

	res := e.ciStatus(th, map[string]any{"final": true, "head": shaA})
	fs := res.Details["failures"].([]any)
	require.Len(t, fs, 2)
	build := fs[0].(map[string]any)
	assert.Equal(t, "check_run:31", build["id"])
	assert.Equal(t, true, build["logTruncated"])
	tail := build["logTail"].(string)
	lines := strings.Split(tail, "\n")
	assert.Len(t, lines, ciLogLines)
	assert.Equal(t, "line 21", lines[0])
	assert.Equal(t, "line 100", lines[len(lines)-1])
	assert.Equal(t, map[string]any{"id": "check_run:32", "name": "lint", "conclusion": "timed_out", "url": "https://ci.test/32"}, fs[1])
	assert.Contains(t, res.Text, "Log tail of build (earlier lines omitted):\n```\nline 21\n")
	assert.Contains(t, res.Text, "Open the other failures at their URL")
	assert.Equal(t, []string{"check_run:31 wait", "check_run:32 wait"}, e.seenKeys(th))

	// 回流：已看过的失败不再投递
	e.fake.SetRollup(shaA, "FAILURE")
	e.s.rollup(e.ctx, 42, 12, false)
	e.s.flush(e.ctx)
	assert.Empty(t, e.delivered())
	assert.Zero(t, e.outboxCount())

	// lint 重跑后再次失败（新的运行）：只回流 lint
	e.fake.SetChecks(shaA, []githubtest.CheckRun{
		{ID: 31, Name: "build", Conclusion: "failure", App: "github-actions", URL: "https://ci.test/31"},
		{ID: 35, Name: "lint", Conclusion: "failure", URL: "https://ci.test/35"},
	}, nil)
	e.s.rollup(e.ctx, 42, 12, false)
	e.s.flush(e.ctx)
	got := e.delivered()
	require.Len(t, got, 1)
	assert.Contains(t, got[0], "- lint (failure) https://ci.test/35")
	assert.NotContains(t, got[0], "build")
}

// github_ci_ack 只记当前头提交上存在、已完成且失败的运行；成功、运行中、不存在的列为 ignored。
func TestCIAck(t *testing.T) {
	e, _, th := ciEnv(t)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{
		{ID: 41, Name: "build", Conclusion: "failure"},
		{ID: 42, Name: "lint", Conclusion: "success"},
		{ID: 43, Name: "test", Status: "in_progress"},
	}, []githubtest.CommitStatus{{ID: 44, Context: "deploy", State: "failure"}})
	res, err := e.ciCall(th, "github_ci_ack", map[string]any{
		"ids": []any{"check_run:41", "check_run:42", "check_run:43", "check_run:999", "status:44", "check_run:41"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"check_run:41", "status:44"}, res.Details["recorded"])
	assert.Equal(t, []string{"check_run:42", "check_run:43", "check_run:999"}, res.Details["ignored"])
	assert.Equal(t, []string{"check_run:41 ack", "status:44 ack"}, e.seenKeys(th))

	_, err = e.ciCall(th, "github_ci_ack", map[string]any{"ids": []any{}})
	assert.Equal(t, codeInvalidParams, codeOf(err))
}

// 未给 number：没有打开的关联 PR 回 no_pr，多个回 ambiguous_pr；给了 number 或另一个已关闭时照常。
func TestCIStatusTargetPR(t *testing.T) {
	e, _, th := rollupEnv(t)
	_, err := e.ciCall(th, "github_ci_status", map[string]any{})
	assert.Equal(t, codeNoPR, codeOf(err))

	e.deliver("pull_request", prEvent("opened", 12, shaA, 0, nil))
	e.threadCommit(th, shaB)
	e.fake.AddPull(githubtest.Pull{Issue: githubtest.Issue{RepoID: 42, Number: 13, Title: "Other"}, HeadRef: "other", HeadSHA: shaB})
	e.deliver("pull_request", prEvent("opened", 13, shaB, 0, nil))
	require.Equal(t, []int64{12, 13}, e.links(th))
	_, err = e.ciCall(th, "github_ci_status", map[string]any{})
	assert.Equal(t, codeAmbiguousPR, codeOf(err))
	assert.ErrorContains(t, err, "Acme/Widgets#12, Acme/Widgets#13")
	assert.Equal(t, shaB, e.ciStatus(th, map[string]any{"number": 13}).Details["headSha"])
	_, err = e.ciCall(th, "github_ci_status", map[string]any{"repo": "Other/Repo"})
	assert.Equal(t, codeNoPR, codeOf(err))

	e.deliver("pull_request", prEvent("closed", 13, shaB, 0, func(pr map[string]any) { pr["state"] = "closed" }))
	assert.EqualValues(t, 12, e.ciStatus(th, map[string]any{}).Details["number"])
}

// 重跑刚开始：检查运行列表里全是成功（新一轮的 job 还没出现），但头提交上有回到排队的 Actions 运行时总体状态为 pending，
// 文本列出该运行；别的提交上的运行与已结束的运行不算。运行结束后判 success，version 随之改变。
func TestCIStatusActiveRunStaysPending(t *testing.T) {
	e, _, th := ciEnv(t)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 1, Name: "build", Conclusion: "success"}}, nil)
	e.fake.AddRun(githubtest.WorkflowRun{RepoID: 42, Name: "lint", Conclusion: "success", HeadSHA: shaA})
	e.fake.AddRun(githubtest.WorkflowRun{RepoID: 42, Name: "other", Status: "in_progress", HeadSHA: shaB})
	run := e.fake.AddRun(githubtest.WorkflowRun{RepoID: 42, Name: "ci", Status: "queued", Attempt: 2, HeadSHA: shaA})

	res := e.ciStatus(th, map[string]any{})
	assert.Equal(t, "pending", res.Details["state"])
	runs := res.Details["activeRuns"].([]any)
	require.Len(t, runs, 1)
	r := runs[0].(map[string]any)
	assert.True(t, strings.HasSuffix(r["url"].(string), fmt.Sprintf("/Acme/Widgets/actions/runs/%d", run.ID)), r["url"])
	delete(r, "url")
	assert.Equal(t, map[string]any{"id": float64(run.ID), "name": "ci", "status": "queued", "attempt": 2.0}, r)
	assert.Contains(t, res.Text, "CI pending — 0 failed, 0 in progress, 0 queued, 1 passed")
	assert.Contains(t, res.Text, "Workflow runs not finished: ci (attempt 2, queued)")
	v := res.Details["version"].(string)

	e.fake.Lock()
	run.Status, run.Conclusion = "completed", "success"
	e.fake.Unlock()
	res = e.ciStatus(th, map[string]any{})
	assert.Equal(t, "success", res.Details["state"])
	assert.NotContains(t, res.Details, "activeRuns")
	assert.NotEqual(t, v, res.Details["version"])
}

// 提交状态超过翻页上限：列表不完整，列出的都成功时总体状态仍为 pending（不判「全部通过」），文本说明原因。
func TestCIStatusIncompleteStaysPending(t *testing.T) {
	e, _, th := ciEnv(t)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{{Name: "build", Conclusion: "success"}}, statusesOf(ciStatusPages*100+1))
	res := e.ciStatus(th, map[string]any{})
	assert.Equal(t, "pending", res.Details["state"])
	assert.Equal(t, true, res.Details["incomplete"])
	assert.Contains(t, res.Text, "GitHub reports more checks than the 301 listed")

	e.fake.SetChecks(shaA, []githubtest.CheckRun{{Name: "build", Conclusion: "success"}}, statusesOf(ciStatusPages*100))
	res = e.ciStatus(th, map[string]any{})
	assert.Equal(t, "success", res.Details["state"])
	assert.Nil(t, res.Details["incomplete"])
}
