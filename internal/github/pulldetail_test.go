package github

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/github/githubtest"
)

func apiErr(t *testing.T, err error) (int, string) {
	t.Helper()
	var e *Error
	require.ErrorAs(t, err, &e)
	return e.Status, e.Code
}

// 详情给出头提交的失败检查（job、失败步骤）与未解决的评审会话；更早的失败提交单独成组、不带日志入口。
func TestPullDetail(t *testing.T) {
	e, _, th := ciEnv(t)
	pr := e.fake.Pulls[0]
	pr.Commits = []string{shaB}
	pr.ReviewThreads = []githubtest.ReviewThread{
		{ID: "t1", Path: "a.go", Line: 7, Author: "bob", Body: strings.Repeat("长", pullBodyMax+1), Replies: 2},
		{ID: "t2", Path: "a.go", Line: 9, Author: "bob", Body: "已解决", Resolved: true},
		{ID: "t3", Path: "b.go", OriginalLine: 3, Outdated: true, Body: "旧代码"},
	}
	e.fake.SetRollup(shaA, "FAILURE")
	e.fake.SetRollup(shaB, "FAILURE")
	e.fake.SetChecks(shaA, []githubtest.CheckRun{
		{ID: 31, Name: "build", Conclusion: "failure", App: "github-actions", URL: "https://ci.test/31"},
		{ID: 32, Name: "lint", Conclusion: "success", App: "github-actions"},
	}, []githubtest.CommitStatus{{ID: 21, Context: "deploy", State: "error", URL: "https://deploy.test/21"}})
	e.fake.SetChecks(shaB, []githubtest.CheckRun{{ID: 11, Name: "old", Conclusion: "failure", App: "github-actions"}}, nil)
	e.fake.AddJob(githubtest.WorkflowJob{ID: 31, RepoID: 42, Name: "build", Workflow: "CI", Conclusion: "failure", Steps: []githubtest.JobStep{
		{Number: 1, Name: "Checkout", Conclusion: "success"}, {Number: 2, Name: "Run tests", Conclusion: "failure"}, {Number: 3, Name: "Upload", Conclusion: "skipped"},
	}})

	d, err := e.s.PullDetail(e.ctx, th, "ACME/widgets", 12)
	require.NoError(t, err)
	assert.Equal(t, shaA, d.HeadSha)
	assert.Equal(t, apigen.GitHubPullDetailState("open"), d.State)
	job, wf := int64(31), "CI"
	assert.Equal(t, []apigen.GitHubCommitChecks{
		{Sha: shaA, State: "failure", FailureCount: 2, Failures: []apigen.GitHubFailedCheck{
			{ID: "check_run:31", Name: "build", Workflow: &wf, Conclusion: "failure", URL: "https://ci.test/31", JobID: &job, Steps: []string{"Run tests"}},
			{ID: "status:21", Name: "deploy", Conclusion: "error", URL: "https://deploy.test/21", Steps: []string{}},
		}},
		{Sha: shaB, State: "failure", FailureCount: 1, Failures: []apigen.GitHubFailedCheck{
			{ID: "check_run:11", Name: "old", Conclusion: "failure", Steps: []string{}},
		}},
	}, d.Commits)

	assert.Equal(t, 2, d.Reviews.Total)
	assert.False(t, d.Reviews.Incomplete)
	require.Len(t, d.Reviews.Threads, 2)
	first, old := d.Reviews.Threads[0], d.Reviews.Threads[1]
	assert.Equal(t, "bob", first.Author)
	assert.Equal(t, 7, *first.Line)
	assert.Equal(t, 2, first.Replies)
	assert.LessOrEqual(t, len([]rune(first.Body)), pullBodyMax+1)
	assert.Equal(t, "ghost", old.Author)
	assert.Equal(t, 3, *old.Line, "过时的意见用提出时的行号")
	assert.True(t, old.Outdated)
	assert.Empty(t, e.seenKeys(th), "看详情不影响 CI 回流的已知集合")
}

// 评审会话翻页计数；列出的条数有上限，超过读取上限时标为不完整。
func TestPullDetailReviewPaging(t *testing.T) {
	e, _, th := ciEnv(t)
	for i := range 150 {
		e.fake.Pulls[0].ReviewThreads = append(e.fake.Pulls[0].ReviewThreads, githubtest.ReviewThread{ID: fmt.Sprint(i), Path: "a.go", Body: "x"})
	}
	d, err := e.s.PullDetail(e.ctx, th, "", 12)
	require.NoError(t, err)
	assert.Equal(t, 150, d.Reviews.Total)
	assert.Len(t, d.Reviews.Threads, pullMaxThreads)
	assert.False(t, d.Reviews.Incomplete)

	for i := range 200 {
		e.fake.Pulls[0].ReviewThreads = append(e.fake.Pulls[0].ReviewThreads, githubtest.ReviewThread{ID: fmt.Sprint("b", i), Path: "a.go", Body: "x"})
	}
	d, err = e.s.PullDetail(e.ctx, th, "", 12)
	require.NoError(t, err)
	assert.Equal(t, 300, d.Reviews.Total)
	assert.True(t, d.Reviews.Incomplete)
}

// 只能看线程关联的 PR：同仓库的其他 PR、别的线程、取消关联之后都是 not_found，且不向 GitHub 发请求；
// GitHub 账号读不到仓库时是 403 github_forbidden。
func TestPullDetailAccess(t *testing.T) {
	e, _, th := ciEnv(t)
	e.fake.AddPull(githubtest.Pull{Issue: githubtest.Issue{RepoID: 42, Number: 13, Title: "Other"}, HeadRef: "other", HeadSHA: shaB})
	calls := len(e.fake.Calls)
	for _, c := range []struct {
		thread, repo string
		number       int64
	}{{th, "", 13}, {th, "acme/other", 12}, {"T-none", "", 12}} {
		_, err := e.s.PullDetail(e.ctx, c.thread, c.repo, c.number)
		assert.Equal(t, "not_found", codeOf(err), "%+v", c)
		_, err = e.s.PullJobLog(e.ctx, c.thread, c.repo, c.number, 31)
		assert.Equal(t, "not_found", codeOf(err), "%+v", c)
	}
	assert.Len(t, e.fake.Calls, calls)

	e.fake.Fail = map[string]int{"GET /repos/Acme/Widgets/pulls/12": http.StatusNotFound}
	_, err := e.s.PullDetail(e.ctx, th, "", 12)
	status, code := apiErr(t, err)
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "github_forbidden", code)
	_, err = e.s.PullJobLog(e.ctx, th, "", 12, 31)
	_, code = apiErr(t, err)
	assert.Equal(t, "github_forbidden", code)
	e.fake.Fail = nil

	require.NoError(t, e.s.UnlinkPull(e.ctx, th, "", 12))
	_, err = e.s.PullDetail(e.ctx, th, "", 12)
	assert.Equal(t, "not_found", codeOf(err))
}

// 日志只取末尾 60 行、16 KiB；太大、已过期、不属于头提交时各有错误码。
func TestPullJobLog(t *testing.T) {
	e, _, th := ciEnv(t)
	runs := []githubtest.CheckRun{}
	job := func(id int64, log string) {
		runs = append(runs, githubtest.CheckRun{ID: id, Name: fmt.Sprint(id), Conclusion: "failure", App: "github-actions"})
		e.fake.AddJob(githubtest.WorkflowJob{ID: id, RepoID: 42, Name: fmt.Sprint(id), Conclusion: "failure", Log: log})
	}
	var many strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&many, "2026-12-07T08:00:00.0000000Z line %d\n", i)
	}
	job(31, many.String())
	job(32, "only\n")
	job(33, strings.Repeat(strings.Repeat("长", releaseLineMax)+"\n", 60))
	job(34, strings.Repeat("x\n", releaseLogMax/2)+"end")
	runs = append(runs, githubtest.CheckRun{ID: 35, Name: "expired", Conclusion: "failure", App: "github-actions"})
	e.fake.SetChecks(shaA, runs, nil)

	l, err := e.s.PullJobLog(e.ctx, th, "", 12, 31)
	require.NoError(t, err)
	lines := strings.Split(l.Tail, "\n")
	assert.Len(t, lines, 60)
	assert.Equal(t, "line 41", lines[0])
	assert.Equal(t, "line 100", lines[59])
	assert.True(t, l.Truncated)
	assert.Equal(t, shaA, l.HeadSha)

	l, err = e.s.PullJobLog(e.ctx, th, "", 12, 32)
	require.NoError(t, err)
	assert.Equal(t, "only", l.Tail)
	assert.False(t, l.Truncated)

	l, err = e.s.PullJobLog(e.ctx, th, "", 12, 33)
	require.NoError(t, err)
	assert.NotEmpty(t, l.Tail)
	assert.LessOrEqual(t, len(l.Tail), pullLogBytes)
	assert.True(t, l.Truncated)

	_, err = e.s.PullJobLog(e.ctx, th, "", 12, 34)
	status, code := apiErr(t, err)
	assert.Equal(t, http.StatusUnprocessableEntity, status)
	assert.Equal(t, "log_too_large", code)

	_, err = e.s.PullJobLog(e.ctx, th, "", 12, 35)
	_, code = apiErr(t, err)
	assert.Equal(t, "log_unavailable", code)

	// 新提交之后，旧提交的 job 不再给日志
	e.fake.Pulls[0].HeadSHA = shaB
	_, err = e.s.PullJobLog(e.ctx, th, "", 12, 31)
	status, code = apiErr(t, err)
	assert.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "check_outdated", code)
}
