package egress

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

// CI 读取识别：agent 用原生 gh 读 CI 时，出站代理认出下面几类读请求，把 200 的 JSON 响应体（上限 ghWriteBodyMax）交给
// Resolver 的可选能力 CIReadRecorder。GitHub 集成核对线程、PR 与头提交，只在能证明这一次响应完整覆盖了某几项检查运行时，
// 把这几项记入线程的已知集合（github_seen，source egress），之后的 CI 回流不再重复列出（判定在 internal/github/ciegress.go）。
// 这里只识别与截取，不判定；读后复原响应体，不影响放行与令牌脱敏。
//
// 识别依据（cli/cli trunk）：
//   - gh pr checks（pkg/cmd/pr/checks/checks.go 的 populateStatusChecks）：`query PullRequestStatusChecks($id: ID!, $endCursor: String)
//     { node(id: $id) { ...on PullRequest { statusCheckRollup: commits(last: 1) { nodes { commit { statusCheckRollup {
//     contexts(first:100,after:$endCursor) { nodes { __typename ...on StatusContext {…} ...on CheckRun { name checkSuite{…} status
//     conclusion startedAt completedAt detailsUrl isRequired(…) } } pageInfo{hasNextPage,endCursor} } } } } } } }`
//     （api/query_builder.go 的 RequiredStatusCheckRollupGraphQL），按 pageInfo 翻页。CheckRun 不带 databaseId：Actions 的
//     detailsUrl 形如 https://github.com/<o>/<r>/actions/runs/<run>/job/<job>，job id 就是 check run id；其余应用的 detailsUrl
//     由应用自定，没有可用的 id。StatusContext 只有 context / state / targetUrl，没有能映射到提交状态 id 的字段，不记。
//     响应里没有提交 oid，commits(last: 1) 是响应时 PR 的头提交，由 GitHub 集成以头提交上的检查运行逐项核对。
//   - gh pr view --json statusCheckRollup：`repository(owner, name) { pullRequest(number) { statusCheckRollup: commits(last: 1) {…
//     contexts(first:100) { nodes {…} pageInfo{hasNextPage,endCursor} } … } } }`（StatusCheckRollupGraphQLWithoutCountByState）。
//     gh pr status 只取计数（checkRunCountsByState，StatusCheckRollupGraphQLWithCountByState），没有逐项检查，不识别。
//   - gh run view / gh run watch（pkg/cmd/run/shared/shared.go）：GET repos/{o}/{r}/actions/runs/{id} 是运行级汇总（运行 id 不是
//     检查运行 id），不识别；GET …/actions/runs/{id}/jobs?per_page=100 与 …/attempts/{n}/jobs（GetJobs，按 Link 翻页）、
//     GET …/actions/jobs/{id}（--job，GetJob）逐项带 id、head_sha、status、conclusion 与 check_run_url。
//   - gh api 直接读：GET …/commits/{ref}/check-runs、…/check-suites/{id}/check-runs、…/check-runs/{id}（带 head_sha），
//     …/commits/{ref}/status（合并状态：顶层 sha，statuses[].id 是提交状态 id）。

// CIRead 的种类。
const (
	CIReadPullChecks = "pull_checks" // GraphQL：PR 的 commits(last: 1) … statusCheckRollup.contexts（gh pr checks / gh pr view）
	CIReadJobs       = "jobs"        // REST {total_count, jobs[]}（gh run view）
	CIReadJob        = "job"         // REST 单个 job（gh run view --job）
	CIReadCheckRuns  = "check_runs"  // REST {total_count, check_runs[]}
	CIReadCheckRun   = "check_run"   // REST 单个 check run
	CIReadStatus     = "status"      // REST 合并状态 {sha, total_count, statuses[]}
)

// CIRead 是出站代理截取的一次 CI 读取：识别出的读请求与它的 200 JSON 响应体。
type CIRead struct {
	Kind string
	// Repo 是 owner/repo（小写）：REST 取自路径，GraphQL repository(owner, name) 形式取自参数；node(id) 形式为空。
	Repo string
	// Number 是 GraphQL repository { pullRequest(number) } 形式的 PR 编号。
	Number int64
	// PullNodeID 是 GraphQL node(id) 形式的 PR node id。
	PullNodeID string
	// Path 是 GraphQL 响应里从 data 到 commits(last: 1) 连接对象的键（含别名）；其下固定为
	// nodes[0].commit.statusCheckRollup.contexts{nodes, pageInfo{hasNextPage}}（识别时已要求这些字段不带别名）。
	Path []string
	// Status 是上游状态码；Body 是完整的响应体（只读：同一份字节还在转给 orb）。
	Status int
	Body   []byte
}

// CIReadRecorder 是 Resolver 的可选能力：识别出的 CI 读请求以 200 JSON 应答、响应体完整读入（不超过 ghWriteBodyMax）后调用；
// 不实现即不识别、不读响应体。在响应转发之前同步调用，实现方必须立即返回（排队异步处理）。
type CIReadRecorder interface{ GitHubCIRead(r CIRead) }

// ciReadRequest 识别 /gh/ 上的 CI 读请求；不认识、上传主机或 Resolver 不实现 CIReadRecorder 时为 nil。
// GraphQL 的请求体读入（上限 ghWriteBodyMax，带压缩编码的不读）后用 bytes.Reader 复原。
func (h *Handler) ciReadRequest(r *http.Request, t target) *CIRead {
	if !t.gh || t.ghUpload {
		return nil
	}
	if _, ok := h.R.(CIReadRecorder); !ok {
		return nil
	}
	switch r.Method {
	case http.MethodGet:
		ci, ok := ParseCIReadREST(t.ghPath, t.ghRawPath)
		if !ok {
			return nil
		}
		return &ci
	case http.MethodPost:
		p := strings.ToLower(strings.Trim(t.ghPath, "/"))
		if (p != "graphql" && p != "graphql.json") || !identityEncoding(r.Header) {
			return nil
		}
		buf, err := io.ReadAll(io.LimitReader(r.Body, ghWriteBodyMax+1))
		r.Body = readCloser{io.MultiReader(bytes.NewReader(buf), r.Body), r.Body}
		if err != nil || len(buf) > ghWriteBodyMax {
			return nil
		}
		ci, ok := ParseCIReadGraphQL(buf)
		if !ok {
			return nil
		}
		return &ci
	}
	return nil
}

// ciReadResponse 在响应交回 orb 之前截取：只有 200、JSON、没有压缩编码且不超过 ghWriteBodyMax 的响应体才交给 CIReadRecorder；
// 读后复原响应体。
func (h *Handler) ciReadResponse(resp *http.Response, ci *CIRead) {
	if ci == nil || resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "json") || !identityEncoding(resp.Header) {
		return
	}
	buf, err := io.ReadAll(io.LimitReader(resp.Body, ghWriteBodyMax+1))
	resp.Body = readCloser{io.MultiReader(bytes.NewReader(buf), resp.Body), resp.Body}
	if err != nil || len(buf) > ghWriteBodyMax {
		return
	}
	ci.Status, ci.Body = resp.StatusCode, buf
	h.R.(CIReadRecorder).GitHubCIRead(*ci)
}

// ---- REST ----

// ParseCIReadREST 识别 GET 的 CI 读路径（相对 /repos/{owner}/{repo}；/repositories/{id} 形式不识别）。path / rawPath 同 ParseGitHubRequest。
func ParseCIReadREST(path, rawPath string) (CIRead, bool) {
	segs, err := ghSplitPath(path, rawPath)
	if err != nil || len(segs) < 4 || !strings.EqualFold(segs[0], "repos") {
		return CIRead{}, false
	}
	ci := CIRead{Repo: strings.ToLower(segs[1] + "/" + segs[2])}
	rest := segs[3:]
	if n := len(rest); n > 0 {
		rest[n-1] = ghTrimFormat(rest[n-1])
	}
	is := func(i int, lit string) bool { return strings.EqualFold(rest[i], lit) }
	num := func(i int) bool { _, ok := ghDigits(rest[i]); return ok }
	switch {
	// actions/runs/{run}/jobs、actions/runs/{run}/attempts/{n}/jobs
	case len(rest) == 4 && is(0, "actions") && is(1, "runs") && num(2) && is(3, "jobs"),
		len(rest) == 6 && is(0, "actions") && is(1, "runs") && num(2) && is(3, "attempts") && num(4) && is(5, "jobs"):
		ci.Kind = CIReadJobs
	case len(rest) == 3 && is(0, "actions") && is(1, "jobs") && num(2):
		ci.Kind = CIReadJob
	// commits/{ref}/check-runs、check-suites/{id}/check-runs
	case len(rest) == 3 && is(0, "commits") && is(2, "check-runs"),
		len(rest) == 3 && is(0, "check-suites") && num(1) && is(2, "check-runs"):
		ci.Kind = CIReadCheckRuns
	case len(rest) == 2 && is(0, "check-runs") && num(1):
		ci.Kind = CIReadCheckRun
	case len(rest) == 3 && is(0, "commits") && is(2, "status"):
		ci.Kind = CIReadStatus
	default:
		return CIRead{}, false
	}
	return ci, true
}

// ---- GraphQL ----

// ciGQL 是解析 GraphQL CI 读请求的上下文。
type ciGQL struct {
	doc      *ast.QueryDocument
	vars     map[string]any
	defaults map[string]*ast.Value
}

// ParseCIReadGraphQL 识别读 PR 头提交逐项检查的 GraphQL query：文档里恰好一处 `node(id) { … on PullRequest { commits(last: 1) … } }`
// 或 `repository(owner, name) { pullRequest(number) { commits(last: 1) … } }`，其下 nodes.commit.statusCheckRollup.contexts
// 不带 after（第一页），并选了 nodes 与 pageInfo.hasNextPage。contexts 子树与 nodes / commit / statusCheckRollup 都不许别名
// （响应键才能按字段名找到）；带 @skip / @include 的路径不认。mutation 不是读请求。
func ParseCIReadGraphQL(body []byte) (CIRead, bool) {
	obj, err := decodeGHObject(body)
	if err != nil || obj == nil {
		return CIRead{}, false
	}
	query, err := obj.require("query")
	if err != nil {
		return CIRead{}, false
	}
	opName, _, err := obj.str("operationName")
	if err != nil {
		return CIRead{}, false
	}
	vars, err := gqlVariables(obj["variables"])
	if err != nil {
		return CIRead{}, false
	}
	doc, perr := parser.ParseQuery(&ast.Source{Input: query})
	if perr != nil {
		return CIRead{}, false
	}
	op, err := gqlSelectOperation(doc, opName)
	if err != nil || op.Operation != ast.Query {
		return CIRead{}, false
	}
	seen := map[string]bool{}
	for _, f := range doc.Fragments {
		if seen[f.Name] {
			return CIRead{}, false
		}
		seen[f.Name] = true
	}
	g := ciGQL{doc: doc, vars: vars, defaults: map[string]*ast.Value{}}
	for _, d := range op.VariableDefinitions {
		if d.DefaultValue != nil {
			g.defaults[d.Variable] = d.DefaultValue
		}
	}
	roots, ok := g.fields(op.SelectionSet, "Query")
	if !ok {
		return CIRead{}, false
	}
	var found []CIRead
	for _, f := range roots {
		switch f.Name {
		case "node":
			id, ok := g.strArg(f, "id")
			if !ok || len(f.Directives) > 0 {
				continue
			}
			for _, key := range g.commitsKeys(f.SelectionSet) {
				found = append(found, CIRead{Kind: CIReadPullChecks, PullNodeID: id, Path: []string{ciKey(f), key}})
			}
		case "repository":
			owner, ok1 := g.strArg(f, "owner")
			name, ok2 := g.strArg(f, "name")
			if !ok1 || !ok2 || len(f.Directives) > 0 {
				continue
			}
			prs, ok := g.fields(f.SelectionSet, "Repository")
			if !ok {
				return CIRead{}, false
			}
			for _, pr := range prs {
				if pr.Name != "pullRequest" || len(pr.Directives) > 0 {
					continue
				}
				n, ok := g.intArg(pr, "number")
				if !ok {
					continue
				}
				for _, key := range g.commitsKeys(pr.SelectionSet) {
					found = append(found, CIRead{
						Kind: CIReadPullChecks, Repo: strings.ToLower(owner + "/" + name), Number: n, Path: []string{ciKey(f), ciKey(pr), key},
					})
				}
			}
		}
	}
	if len(found) != 1 {
		return CIRead{}, false
	}
	return found[0], true
}

// ciKey 是字段在响应里的键。
func ciKey(f *ast.Field) string {
	if f.Alias != "" {
		return f.Alias
	}
	return f.Name
}

// fields 展开 fragment，收集 set 里在类型 typ 上会被执行的字段：只认没有类型条件或类型条件等于 typ 的 fragment
// （接口与联合的其它成员在 PullRequest / Repository 上不会被执行）。fragment 循环或缺失时 ok 为假。
func (g ciGQL) fields(set ast.SelectionSet, typ string) (out []*ast.Field, ok bool) {
	active := map[string]bool{}
	var walk func(set ast.SelectionSet) bool
	walk = func(set ast.SelectionSet) bool {
		for _, sel := range set {
			switch s := sel.(type) {
			case *ast.Field:
				out = append(out, s)
			case *ast.InlineFragment:
				if len(s.Directives) > 0 || (s.TypeCondition != "" && s.TypeCondition != typ) {
					continue
				}
				if !walk(s.SelectionSet) {
					return false
				}
			case *ast.FragmentSpread:
				def := g.doc.Fragments.ForName(s.Name)
				if def == nil || active[s.Name] {
					return false
				}
				if len(s.Directives) > 0 || (def.TypeCondition != "" && def.TypeCondition != typ) {
					continue
				}
				active[s.Name] = true
				if !walk(def.SelectionSet) {
					return false
				}
				active[s.Name] = false
			default:
				return false
			}
		}
		return true
	}
	return out, walk(set)
}

// commitsKeys 返回 PullRequest 选择集里形如 commits(last: 1) { nodes { commit { statusCheckRollup { contexts(…) {…} } } } }
// 的字段的响应键。
func (g ciGQL) commitsKeys(set ast.SelectionSet) []string {
	fs, ok := g.fields(set, "PullRequest")
	if !ok {
		return nil
	}
	var keys []string
	for _, f := range fs {
		if f.Name != "commits" || len(f.Directives) > 0 {
			continue
		}
		args := map[string]any{}
		for _, a := range f.Arguments {
			v, err := gqlResolve(a.Value, g.vars, g.defaults)
			if err != nil {
				return nil
			}
			args[a.Name] = v
		}
		if n, ok := args["last"].(json.Number); !ok || n.String() != "1" {
			continue
		}
		if args["first"] != nil || args["after"] != nil || args["before"] != nil {
			continue
		}
		if g.rollupContexts(f.SelectionSet) {
			keys = append(keys, ciKey(f))
		}
	}
	return keys
}

// rollupContexts 报告 commits 连接的选择集是否为 nodes { commit { statusCheckRollup { contexts(第一页) { nodes … pageInfo { hasNextPage } } } } }，
// 路径上的字段都不带别名与指令。
func (g ciGQL) rollupContexts(set ast.SelectionSet) bool {
	nodes := g.plain(set, "PullRequestCommitConnection", "nodes")
	if nodes == nil {
		return false
	}
	commit := g.plain(nodes.SelectionSet, "PullRequestCommit", "commit")
	if commit == nil {
		return false
	}
	rollup := g.plain(commit.SelectionSet, "Commit", "statusCheckRollup")
	if rollup == nil {
		return false
	}
	ctx := g.plain(rollup.SelectionSet, "StatusCheckRollup", "contexts")
	if ctx == nil || !g.noAliases(ctx.SelectionSet, map[string]bool{}) {
		return false
	}
	// after / before 必须为 null：字面量 null，或引用未提供、也没有默认值的变量（GraphQL 视同未给这个参数；gh pr checks 的
	// 第一页即如此）
	for _, a := range ctx.Arguments {
		if a.Name != "after" && a.Name != "before" {
			continue
		}
		v, err := gqlResolve(a.Value, g.vars, g.defaults)
		if _, unset := v.(gqlUnresolved); err != nil || (v != nil && !unset) {
			return false
		}
	}
	if g.plain(ctx.SelectionSet, "StatusCheckRollupContextConnection", "nodes") == nil {
		return false
	}
	pi := g.plain(ctx.SelectionSet, "StatusCheckRollupContextConnection", "pageInfo")
	return pi != nil && g.plain(pi.SelectionSet, "PageInfo", "hasNextPage") != nil
}

// plain 返回 set 里唯一一个名为 name、不带别名与指令的字段；没有或同名字段不止一个时为 nil。
func (g ciGQL) plain(set ast.SelectionSet, typ, name string) *ast.Field {
	fs, ok := g.fields(set, typ)
	if !ok {
		return nil
	}
	var hit *ast.Field
	for _, f := range fs {
		if f.Name != name && ciKey(f) != name {
			continue
		}
		if hit != nil || ciKey(f) != f.Name || len(f.Directives) > 0 {
			return nil
		}
		hit = f
	}
	return hit
}

// noAliases 报告选择集（含 fragment）里没有任何别名：检查项的 __typename、status、conclusion、detailsUrl、databaseId
// 才能按字段名从响应里取。
func (g ciGQL) noAliases(set ast.SelectionSet, active map[string]bool) bool {
	for _, sel := range set {
		switch s := sel.(type) {
		case *ast.Field:
			if ciKey(s) != s.Name || !g.noAliases(s.SelectionSet, active) {
				return false
			}
		case *ast.InlineFragment:
			if !g.noAliases(s.SelectionSet, active) {
				return false
			}
		case *ast.FragmentSpread:
			def := g.doc.Fragments.ForName(s.Name)
			if def == nil || active[s.Name] {
				return false
			}
			active[s.Name] = true
			if !g.noAliases(def.SelectionSet, active) {
				return false
			}
			active[s.Name] = false
		default:
			return false
		}
	}
	return true
}

// strArg 取字段的非空字符串参数（字面量或变量）。
func (g ciGQL) strArg(f *ast.Field, name string) (string, bool) {
	a := f.Arguments.ForName(name)
	if a == nil {
		return "", false
	}
	v, err := gqlResolve(a.Value, g.vars, g.defaults)
	s, ok := v.(string)
	return s, err == nil && ok && s != ""
}

// intArg 取字段的正整数参数。
func (g ciGQL) intArg(f *ast.Field, name string) (int64, bool) {
	a := f.Arguments.ForName(name)
	if a == nil {
		return 0, false
	}
	v, err := gqlResolve(a.Value, g.vars, g.defaults)
	n, ok := v.(json.Number)
	if err != nil || !ok {
		return 0, false
	}
	i, err := n.Int64()
	return i, err == nil && i > 0
}
