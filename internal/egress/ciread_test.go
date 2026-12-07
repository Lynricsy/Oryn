package egress

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

// ghChecksQuery 是 gh pr checks 发出的查询（cli/cli api/query_builder.go RequiredStatusCheckRollupGraphQL 经 shortenQuery 后的形态）。
const ghChecksQuery = `query PullRequestStatusChecks($id: ID!, $endCursor: String) { node(id: $id) { ...on PullRequest { ` +
	`statusCheckRollup: commits(last: 1) { nodes { commit { statusCheckRollup { contexts(first:100,after:$endCursor) { nodes { __typename ` +
	`...on StatusContext { context,state,targetUrl,createdAt,description,isRequired(pullRequestId: $id) }, ` +
	`...on CheckRun { name,checkSuite{workflowRun{event,workflow{name}}},status,conclusion,startedAt,completedAt,detailsUrl,isRequired(pullRequestId: $id) } }, ` +
	`pageInfo{hasNextPage,endCursor} } } } } } } } }`

// ghViewQuery 是 gh pr view --json statusCheckRollup 的形态（StatusCheckRollupGraphQLWithoutCountByState）。
const ghViewQuery = `query PullRequestByNumber($owner: String!, $repo: String!, $pr_number: Int!) { repository(owner: $owner, name: $repo) { ` +
	`pullRequest(number: $pr_number) { number, statusCheckRollup: commits(last: 1) { nodes { commit { statusCheckRollup { contexts(first:100) { ` +
	`nodes { __typename ...on CheckRun { name,status,conclusion,detailsUrl } }, pageInfo{hasNextPage,endCursor} } } } } } } } }`

func TestParseCIReadGraphQL(t *testing.T) {
	got, ok := ParseCIReadGraphQL(gqlBody(t, ghChecksQuery, map[string]any{"id": "PR_kwDOA"}, "PullRequestStatusChecks"))
	require.True(t, ok, "gh pr checks 第一页（endCursor 缺省）")
	assert.Equal(t, CIRead{Kind: CIReadPullChecks, PullNodeID: "PR_kwDOA", Path: []string{"node", "statusCheckRollup"}}, got)

	got, ok = ParseCIReadGraphQL(gqlBody(t, ghChecksQuery, map[string]any{"id": "PR_kwDOA", "endCursor": nil}, ""))
	require.True(t, ok, "endCursor 显式为 null 同样是第一页")
	assert.Equal(t, "PR_kwDOA", got.PullNodeID)

	got, ok = ParseCIReadGraphQL(gqlBody(t, ghViewQuery, map[string]any{"owner": "Acme", "repo": "Widgets", "pr_number": 12}, ""))
	require.True(t, ok, "gh pr view 的 repository.pullRequest 形式")
	assert.Equal(t, CIRead{Kind: CIReadPullChecks, Repo: "acme/widgets", Number: 12, Path: []string{"repository", "pullRequest", "statusCheckRollup"}}, got)

	frag := `query Q { node(id: "PR_1") { ...F } } fragment F on PullRequest { c: commits(last: 1) { nodes { commit { statusCheckRollup { ` +
		`contexts(first: 50) { nodes { ... on CheckRun { databaseId status conclusion } } pageInfo { hasNextPage } } } } } } }`
	got, ok = ParseCIReadGraphQL(gqlBody(t, frag, nil, ""))
	require.True(t, ok, "具名 fragment、字面量 id、commits 别名")
	assert.Equal(t, CIRead{Kind: CIReadPullChecks, PullNodeID: "PR_1", Path: []string{"node", "c"}}, got)

	ctxs := func(args, sel string) string {
		return `query { node(id: "PR_1") { ... on PullRequest { commits(last: 1) { nodes { commit { statusCheckRollup { contexts` + args + ` { ` + sel + ` } } } } } } } }`
	}
	const okSel = `nodes { __typename ... on CheckRun { status conclusion detailsUrl } } pageInfo { hasNextPage }`
	_, ok = ParseCIReadGraphQL(gqlBody(t, ctxs("(first: 100)", okSel), nil, ""))
	require.True(t, ok, "对照")

	for name, body := range map[string][]byte{
		"翻到第二页":          gqlBody(t, ghChecksQuery, map[string]any{"id": "PR_kwDOA", "endCursor": "Y3Vyc29y"}, ""),
		"没选 pageInfo":    gqlBody(t, ctxs("(first: 100)", `nodes { __typename ... on CheckRun { status conclusion } }`), nil, ""),
		"没选 hasNextPage": gqlBody(t, ctxs("(first: 100)", `nodes { __typename } pageInfo { endCursor }`), nil, ""),
		"没选 nodes":       gqlBody(t, ctxs("(first: 100)", `pageInfo { hasNextPage }`), nil, ""),
		"contexts 里有别名":  gqlBody(t, ctxs("(first: 100)", `nodes { __typename ... on CheckRun { status conclusion: status } } pageInfo { hasNextPage }`), nil, ""),
		"gh pr status 只取计数": gqlBody(t, `query { node(id: "PR_1") { ... on PullRequest { statusCheckRollup: commits(last: 1) { nodes { commit { statusCheckRollup { contexts { `+
			`checkRunCount, checkRunCountsByState { state, count }, statusContextCount } } } } } } } }`, nil, ""),
		"只有汇总状态": gqlBody(t, `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){pullRequest(number:$number){headRefOid commits(last:1){nodes{commit{statusCheckRollup{state}}}}}}}`,
			map[string]any{"owner": "a", "name": "b", "number": 1}, ""),
		"不是最后一个提交":       gqlBody(t, strings.Replace(ctxs("(first: 100)", okSel), "last: 1", "last: 2", 1), nil, ""),
		"别的类型上的 commits": gqlBody(t, strings.Replace(ctxs("(first: 100)", okSel), "on PullRequest", "on Issue", 1), nil, ""),
		"带指令":            gqlBody(t, strings.Replace(ctxs("(first: 100)", okSel), "commits(last: 1)", "commits(last: 1) @include(if: true)", 1), nil, ""),
		"两个 PR": gqlBody(t, `query { a: node(id: "PR_1") { ... on PullRequest { ...C } } b: node(id: "PR_2") { ... on PullRequest { ...C } } } `+
			`fragment C on PullRequest { commits(last: 1) { nodes { commit { statusCheckRollup { contexts(first: 1) { `+okSel+` } } } } } }`, nil, ""),
		"缺 id 变量":  gqlBody(t, ghChecksQuery, nil, ""),
		"mutation": gqlBody(t, `mutation { addComment(input: {subjectId: "PR_1", body: "x"}) { clientMutationId } }`, nil, ""),
		"不是 JSON":  []byte(`query { node }`),
		"语法错误":     gqlBody(t, `query { node(id: "PR_1") {`, nil, ""),
	} {
		_, ok := ParseCIReadGraphQL(body)
		assert.False(t, ok, name)
		if name != "不是 JSON" && name != "语法错误" {
			var in struct{ Query string }
			require.NoError(t, json.Unmarshal(body, &in))
			_, err := parser.ParseQuery(&ast.Source{Input: in.Query})
			assert.Nil(t, err, "%s：查询本身合法，被拒是因为形态", name)
		}
	}
}

func TestParseCIReadREST(t *testing.T) {
	for path, want := range map[string]string{
		"/repos/Acme/Widgets/actions/runs/77/jobs":            CIReadJobs,
		"/repos/acme/widgets/actions/runs/77/attempts/2/jobs": CIReadJobs,
		"/repos/acme/widgets/actions/jobs/901":                CIReadJob,
		"/repos/acme/widgets/commits/a1b2/check-runs":         CIReadCheckRuns,
		"/repos/acme/widgets/commits/feat%2Fx/check-runs":     CIReadCheckRuns,
		"/repos/acme/widgets/check-suites/5/check-runs":       CIReadCheckRuns,
		"/repos/acme/widgets/check-runs/901":                  CIReadCheckRun,
		"/repos/acme/widgets/commits/a1b2/status":             CIReadStatus,
		"/repos/acme/widgets/commits/a1b2/status/":            CIReadStatus,
	} {
		got, ok := ParseCIReadREST(path, "")
		require.True(t, ok, path)
		assert.Equal(t, CIRead{Kind: want, Repo: "acme/widgets"}, got, path)
	}
	for _, path := range []string{
		"/repos/acme/widgets/actions/runs/77",             // 运行级汇总
		"/repos/acme/widgets/actions/runs/77/logs",        // 日志压缩包
		"/repos/acme/widgets/actions/runs",                // 运行列表
		"/repos/acme/widgets/commits/a1b2/statuses",       // 全部提交状态（没有 total_count）
		"/repos/acme/widgets/check-runs/901/annotations",  // 注释
		"/repos/acme/widgets/actions/jobs/abc",            // 非数字 id
		"/repositories/42/commits/a1b2/check-runs",        // 只有仓库 id
		"/repos/acme/widgets/../widgets/actions/jobs/901", // 非规范路径
	} {
		_, ok := ParseCIReadREST(path, "")
		assert.False(t, ok, path)
	}
}

// ciR 是实现 CIReadRecorder 的 fakeR。
type ciR struct {
	fakeR
	mu  *sync.Mutex
	got *[]CIRead
}

func (c ciR) GitHubCIRead(r CIRead) {
	c.mu.Lock()
	defer c.mu.Unlock()
	*c.got = append(*c.got, r)
}

func (c ciR) take() []CIRead {
	c.mu.Lock()
	defer c.mu.Unlock()
	g := *c.got
	*c.got = nil
	return g
}

// 出站代理只截取识别出的 CI 读请求的 200 JSON 响应：请求体与响应体原样到达两端（响应照常脱敏），交出去的是上游原文；
// 非 200、不是 JSON、超过上限、运行级汇总与写操作都不交。
func TestCIReadProxy(t *testing.T) {
	var gotBody string
	var code int
	ctype := "application/json; charset=utf-8"
	body := `{"data":{"node":{"statusCheckRollup":{"nodes":[]}}},"echo":"T0KEN"}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", ctype)
		w.WriteHeader(code)
		fmt.Fprint(w, body)
	}))
	defer up.Close()
	rec := &writeRec{}
	r := ciR{fakeR: fakeR{gh: "T0KEN", pol: Policy{GitHub: &GitHubAccess{APIOrigin: up.URL}}, rec: rec}, mu: &sync.Mutex{}, got: &[]CIRead{}}
	srv := httptest.NewServer(NewHandler("orb-x", r))
	defer srv.Close()

	gql := gqlBody(t, ghChecksQuery, map[string]any{"id": "PR_kwDOA"}, "PullRequestStatusChecks")
	code = http.StatusOK
	resp, out := post(t, srv.URL+"/gh/api.github.com/graphql", gql, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, string(gql), gotBody, "请求体原样转发")
	assert.Equal(t, strings.Replace(body, "T0KEN", "oryn-redacted", 1), out, "响应体完整且照常脱敏")
	got := r.take()
	require.Len(t, got, 1)
	assert.Equal(t, CIRead{Kind: CIReadPullChecks, PullNodeID: "PR_kwDOA", Path: []string{"node", "statusCheckRollup"}, Status: 200, Body: []byte(body)}, got[0])
	begins, ends := rec.take()
	assert.Empty(t, begins, "query 不是写操作")
	assert.Empty(t, ends)

	jobs := srv.URL + "/gh/api.github.com/repos/Acme/Widgets/actions/runs/77/jobs?per_page=100"
	g := do(t, "GET", jobs, nil)
	g.Body.Close()
	got = r.take()
	require.Len(t, got, 1)
	assert.Equal(t, CIReadJobs, got[0].Kind)
	assert.Equal(t, "acme/widgets", got[0].Repo)

	cases := []struct {
		name, method, path string
		code               int
		ctype, body        string
	}{
		{"403", "GET", "/repos/a/b/actions/runs/77/jobs", http.StatusForbidden, ctype, body},
		{"304", "GET", "/repos/a/b/actions/jobs/9", http.StatusNotModified, ctype, ""},
		{"不是 JSON", "GET", "/repos/a/b/actions/jobs/9", http.StatusOK, "text/plain", body},
		{"超过上限", "GET", "/repos/a/b/actions/jobs/9", http.StatusOK, ctype, `{"x":"` + strings.Repeat("a", ghWriteBodyMax) + `"}`},
		{"运行级汇总", "GET", "/repos/a/b/actions/runs/77", http.StatusOK, ctype, body},
		{"认不出的 query", "POST", "/graphql", http.StatusOK, ctype, body},
	}
	for _, c := range cases {
		code, ctype, body = c.code, c.ctype, c.body
		var resp *http.Response
		var out string
		if c.method == "POST" {
			resp, out = post(t, srv.URL+"/gh/api.github.com"+c.path, gqlBody(t, `query { viewer { login } }`, nil, ""), nil)
		} else {
			resp = do(t, c.method, srv.URL+"/gh/api.github.com"+c.path, nil)
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			out = string(b)
		}
		assert.Equal(t, c.code, resp.StatusCode, c.name)
		assert.Len(t, out, len(strings.ReplaceAll(c.body, "T0KEN", "oryn-redacted")), "%s：响应体完整转发", c.name)
		assert.Empty(t, r.take(), c.name)
	}

	// 写操作走审计，不截取
	code, ctype, body = http.StatusOK, "application/json", `{"data":{}}`
	resp, _ = post(t, srv.URL+"/gh/api.github.com/graphql", gqlBody(t, `mutation { addComment(input: {subjectId: "PR_1", body: "x"}) { clientMutationId } }`, nil, ""), nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Empty(t, r.take())
	_, ends = rec.take()
	assert.Len(t, ends, 1)
}
