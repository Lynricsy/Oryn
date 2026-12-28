package github

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/github/githubtest"
)

// ciReadEnv 建 rollupEnv，把 PR #12（头提交 shaA，CI 进行中）关联到线程，返回线程与它的 orb。
func ciReadEnv(t *testing.T) (*testEnv, string, string) {
	e, _, th := rollupEnv(t)
	e.fake.SetRollup(shaA, "PENDING")
	e.deliver("pull_request", prEvent("opened", 12, shaA, 0, nil))
	require.Equal(t, []int64{12}, e.links(th))
	thr, err := e.st.Q.GetThread(e.ctx, th)
	require.NoError(t, err)
	return e, th, *thr.OrbID
}

// ghChecksResp 是 gh pr checks（node(id) 形式，commits 别名为 statusCheckRollup）的响应；hasNext 为 nil 时不带 pageInfo。
func ghChecksResp(t *testing.T, hasNext *bool, nodes ...map[string]any) []byte {
	t.Helper()
	ctxs := map[string]any{"nodes": nodes}
	if hasNext != nil {
		ctxs["pageInfo"] = map[string]any{"hasNextPage": *hasNext, "endCursor": "Y3Vy"}
	}
	b, err := json.Marshal(map[string]any{"data": map[string]any{"node": map[string]any{"statusCheckRollup": map[string]any{
		"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": map[string]any{"contexts": ctxs}}}},
	}}}})
	require.NoError(t, err)
	return b
}

// actionsRun 是 gh pr checks 响应里的一个 Actions 检查运行（detailsUrl 带 job id）；conclusion 为空表示还在运行。
func actionsRun(job int64, status, conclusion string) map[string]any {
	n := map[string]any{
		"__typename": "CheckRun", "name": fmt.Sprintf("job-%d", job), "status": status,
		"detailsUrl": fmt.Sprintf("https://github.com/Acme/Widgets/actions/runs/9/job/%d", job),
	}
	if conclusion != "" {
		n["conclusion"] = conclusion
	}
	return n
}

func prChecksRead(t *testing.T, number int64, body []byte) egress.CIRead {
	return egress.CIRead{Kind: egress.CIReadPullChecks, PullNodeID: githubtest.PullNodeID(42, number), Path: []string{"node", "statusCheckRollup"}, Status: 200, Body: body}
}

func jobsRead(t *testing.T, total int, jobs ...map[string]any) egress.CIRead {
	t.Helper()
	b, err := json.Marshal(map[string]any{"total_count": total, "jobs": jobs})
	require.NoError(t, err)
	return egress.CIRead{Kind: egress.CIReadJobs, Repo: "acme/widgets", Status: 200, Body: b}
}

func job(id int64, sha, status, conclusion string) map[string]any {
	j := map[string]any{
		"id": id, "run_id": 9, "head_sha": sha, "status": status, "conclusion": nil, "name": fmt.Sprintf("job-%d", id),
		"check_run_url": fmt.Sprintf("https://api.github.com/repos/Acme/Widgets/check-runs/%d", id),
	}
	if conclusion != "" {
		j["conclusion"] = conclusion
	}
	return j
}

// gh pr checks 读到的已完成失败项记入已知集合（经任务队列）；还在运行的、StatusContext 与没有 job id 的不记。之后 CI 回流
// 只列出响应里没有的失败，已记入的不再重复；同样的读取再来一次不再向 GitHub 核对。
func TestCIReadPullChecksRecorded(t *testing.T) {
	e, th, orbID := ciReadEnv(t)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{
		{ID: 101, Name: "build", Conclusion: "failure", URL: "https://ci.test/101"},
		{ID: 102, Name: "lint", Status: "in_progress", URL: "https://ci.test/102"},
		{ID: 104, Name: "ext", Conclusion: "failure", URL: "https://ci.test/104"},
	}, nil)
	no := false
	body := ghChecksResp(t, &no,
		actionsRun(101, "COMPLETED", "FAILURE"),
		actionsRun(102, "IN_PROGRESS", ""),
		map[string]any{"__typename": "CheckRun", "status": "COMPLETED", "conclusion": "FAILURE", "detailsUrl": "https://ci.example.com/build/104"},
		map[string]any{"__typename": "StatusContext", "context": "ci/legacy", "state": "FAILURE", "targetUrl": "https://ci.test/s"},
	)
	e.fake.ResetCalls()
	e.s.GitHubCIRead(orbID, prChecksRead(t, 12, body))
	e.drain()
	assert.Equal(t, []string{"check_run:101 egress"}, e.seenKeys(th))
	assert.Len(t, e.fake.CallsTo("GET", "/repos/Acme/Widgets/pulls/12"), 1, "按 node id 对上 PR")
	assert.Len(t, e.fake.CallsTo("GET", "/repos/Acme/Widgets/commits/"+shaA+"/check-runs"), 1, "逐项核对头提交")

	e.fake.ResetCalls()
	e.s.GitHubCIRead(orbID, prChecksRead(t, 12, body))
	e.drain()
	assert.Empty(t, e.fake.Calls, "node id 有缓存，已知项不再核对")

	// lint 跑完也失败了，另有 ext 失败：回流只列响应里没有的（lint、ext），build 已经看过
	e.fake.SetRollup(shaA, "FAILURE")
	e.fake.SetChecks(shaA, []githubtest.CheckRun{
		{ID: 101, Name: "build", Conclusion: "failure", URL: "https://ci.test/101"},
		{ID: 102, Name: "lint", Conclusion: "failure", URL: "https://ci.test/102"},
		{ID: 104, Name: "ext", Conclusion: "failure", URL: "https://ci.test/104"},
	}, nil)
	e.s.rollup(e.ctx, 42, 12, false)
	e.s.flush(e.ctx)
	got := e.delivered()
	require.Len(t, got, 1)
	assert.Equal(t, []eventCheck{{"lint", "failure", "https://ci.test/102"}, {"ext", "failure", "https://ci.test/104"}}, eventOf(t, got[0]).Items[0].Checks)
	assert.NotContains(t, got[0], "build")
}

// 全部失败项都已由 gh 读到：转为失败时不回流。
func TestCIReadSuppressesDelivery(t *testing.T) {
	e, th, orbID := ciReadEnv(t)
	e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 101, Name: "build", Conclusion: "failure", URL: "https://ci.test/101"}}, nil)
	require.NoError(t, e.s.recordCIRead(e.ctx, orbID, jobsRead(t, 1, job(101, shaA, "completed", "failure"))))
	assert.Equal(t, []string{"check_run:101 egress"}, e.seenKeys(th))

	e.fake.SetRollup(shaA, "FAILURE")
	e.s.rollup(e.ctx, 42, 12, false)
	e.s.flush(e.ctx)
	assert.Empty(t, e.delivered())
	assert.Zero(t, e.outboxCount())
}

// REST：gh run view 的 jobs 与合并状态，响应自带提交且等于 PR 头提交时，记入已完成的项（不再向 GitHub 核对）。
func TestCIReadRESTRecorded(t *testing.T) {
	e, th, orbID := ciReadEnv(t)
	e.fake.ResetCalls()
	require.NoError(t, e.s.recordCIRead(e.ctx, orbID, jobsRead(t, 3,
		job(201, shaA, "completed", "failure"), job(202, shaA, "in_progress", ""), job(203, shaA, "completed", "success"))))
	status := egress.CIRead{Kind: egress.CIReadStatus, Repo: "acme/widgets", Status: 200, Body: []byte(`{"state":"failure","sha":"` + shaA +
		`","total_count":2,"statuses":[{"id":7,"context":"ci/a","state":"failure"},{"id":8,"context":"ci/b","state":"pending"}]}`)}
	require.NoError(t, e.s.recordCIRead(e.ctx, orbID, status))
	assert.Equal(t, []string{"check_run:201 egress", "check_run:203 egress", "status:7 egress"}, e.seenKeys(th))
	assert.Empty(t, e.fake.Calls)
}

// 不能证明完整覆盖的读取一律不记。
func TestCIReadNotProvable(t *testing.T) {
	no, yes := false, true
	failed := actionsRun(101, "COMPLETED", "FAILURE")
	cases := map[string]func(t *testing.T) egress.CIRead{
		"另一个 PR":     func(t *testing.T) egress.CIRead { return prChecksRead(t, 99, ghChecksResp(t, &no, failed)) },
		"分页未全":       func(t *testing.T) egress.CIRead { return prChecksRead(t, 12, ghChecksResp(t, &yes, failed)) },
		"缺 pageInfo": func(t *testing.T) egress.CIRead { return prChecksRead(t, 12, ghChecksResp(t, nil, failed)) },
		"403": func(t *testing.T) egress.CIRead {
			r := prChecksRead(t, 12, ghChecksResp(t, &no, failed))
			r.Status = 403
			return r
		},
		"带 errors 的部分结果": func(t *testing.T) egress.CIRead {
			var m map[string]any
			require.NoError(t, json.Unmarshal(ghChecksResp(t, &no, failed), &m))
			m["errors"] = []any{map[string]any{"message": "timeout"}}
			b, _ := json.Marshal(m)
			return prChecksRead(t, 12, b)
		},
		"只有汇总红灯": func(t *testing.T) egress.CIRead {
			return prChecksRead(t, 12, []byte(`{"data":{"node":{"statusCheckRollup":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE"}}}]}}}}`))
		},
		"不在头提交上的运行": func(t *testing.T) egress.CIRead {
			return prChecksRead(t, 12, ghChecksResp(t, &no, actionsRun(555, "COMPLETED", "FAILURE")))
		},
		"头提交不符": func(t *testing.T) egress.CIRead { return jobsRead(t, 1, job(101, shaB, "completed", "failure")) },
		"提交不唯一": func(t *testing.T) egress.CIRead {
			return jobsRead(t, 2, job(101, shaA, "completed", "failure"), job(102, shaB, "completed", "failure"))
		},
		"还在运行": func(t *testing.T) egress.CIRead { return jobsRead(t, 1, job(101, shaA, "in_progress", "")) },
		"REST 条数少于 total_count": func(t *testing.T) egress.CIRead {
			return jobsRead(t, 2, job(101, shaA, "completed", "failure"))
		},
		"别的仓库": func(t *testing.T) egress.CIRead {
			r := jobsRead(t, 1, job(101, shaA, "completed", "failure"))
			r.Repo = "acme/other"
			return r
		},
		"合并状态条数不全": func(t *testing.T) egress.CIRead {
			return egress.CIRead{Kind: egress.CIReadStatus, Repo: "acme/widgets", Status: 200,
				Body: []byte(`{"sha":"` + shaA + `","total_count":2,"statuses":[{"id":7,"state":"failure"}]}`)}
		},
		"解析失败": func(t *testing.T) egress.CIRead {
			return egress.CIRead{Kind: egress.CIReadJobs, Repo: "acme/widgets", Status: 200, Body: []byte(`{"total_count":`)}
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			e, th, orbID := ciReadEnv(t)
			e.fake.SetChecks(shaA, []githubtest.CheckRun{{ID: 101, Name: "build", Conclusion: "failure", URL: "https://ci.test/101"}}, nil)
			require.NoError(t, e.s.recordCIRead(e.ctx, orbID, mk(t)))
			assert.Empty(t, e.seenKeys(th))
		})
	}
}

// PR 已关闭、或 orb 上不止一个未归档工作线程（定位不到唯一线程）：不记。
func TestCIReadNoTarget(t *testing.T) {
	e, th, orbID := ciReadEnv(t)
	e.deliver("pull_request", prEvent("closed", 12, shaA, 0, func(pr map[string]any) { pr["state"] = "closed" }))
	require.NoError(t, e.s.recordCIRead(e.ctx, orbID, jobsRead(t, 1, job(101, shaA, "completed", "failure"))))
	assert.Empty(t, e.seenKeys(th), "PR 已关闭")

	e, th, orbID = ciReadEnv(t)
	_, err := e.st.DB.ExecContext(e.ctx, `INSERT INTO threads (id, project_id, orb_id, title, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
		SELECT 'thr-2', project_id, orb_id, title, title_source, state, state_changed_at, 'd2', created_at, updated_at, kind FROM threads WHERE id = ?`, th)
	require.NoError(t, err)
	require.NoError(t, e.s.recordCIRead(e.ctx, orbID, jobsRead(t, 1, job(101, shaA, "completed", "failure"))))
	assert.Empty(t, e.seenKeys(th), "orb 上不止一个工作线程")
}
