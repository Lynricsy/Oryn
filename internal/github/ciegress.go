package github

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 出站代理可证明的 CI 读取：agent 用原生 gh 读 CI（gh pr checks、gh pr view、gh run view、gh api …/check-runs 等）时，
// 出站代理把识别出的读请求的 200 响应交过来（egress.CIRead，识别依据见 egress/ciread.go）。只有能证明「这一次响应完整覆盖了
// 某几项检查运行」时，才把这几项记入线程的已知集合（github_seen，source egress），之后的 CI 回流不再列出它们。规则（不可放宽）：
//   - HTTP 200，响应体完整解析（GraphQL 不带 errors）；
//   - 能定位到调用 orb 唯一未归档工作线程（orbThread）未取消关联的、打开的 PR：REST 按路径里的仓库与响应里的提交，GraphQL
//     按 repository(owner, name).pullRequest(number) 或 node(id) 对上该 PR，对不上（另一个 PR）或对上不止一个的不记；
//   - 响应对应的提交就是该 PR 当前头提交（github_pulls.head_sha）：REST 响应逐项带提交，须全部相等；GraphQL 的响应不带提交
//     （commits(last: 1) 是响应时的头提交），逐项以头提交上的检查运行列表核对，不在其中的不记；
//   - 覆盖完整：GraphQL 的 pageInfo.hasNextPage 必须为 false（缺 pageInfo 不记），REST 列表的条数必须等于 total_count；
//   - 每项带可映射的标识（check_run:<id> / status:<id>）与最终结论：检查运行 status 为 completed 且有 conclusion，提交状态为
//     success / failure / error。还在排队、运行或 pending 的项不记；只有汇总状态（运行级、计数）的响应不记。
// 不满足的一律不记，也不用仓库级时间戳之类的启发式。

// seenEgress 是已知集合的来源：出站代理能证明完整覆盖的读取。
const seenEgress = "egress"

// ciReadPages 是 GraphQL 读取核对头提交检查运行列表时最多翻的页数（每页 100）；超出部分里的检查运行不记。
const ciReadPages = 5

// actionsJobURL 匹配 Actions 检查运行的 detailsUrl：job id 就是 check run id。
var actionsJobURL = regexp.MustCompile(`^https://github\.com/[^/]+/[^/]+/actions/runs/\d+/job/(\d+)(?:[/?#]|$)`)

// checkRunURLID 取 job 的 check_run_url（…/check-runs/<id>）末尾的 id。
var checkRunURLID = regexp.MustCompile(`/check-runs/(\d+)$`)

// GitHubCIRead 实现 orbs.GitHub：出站代理截取的 CI 读取排进任务队列处理，不阻塞出站响应；队列满时丢弃（只记日志）。
func (s *Service) GitHubCIRead(orbID string, r egress.CIRead) {
	if !s.enqueue(func(ctx context.Context) {
		if err := s.recordCIRead(ctx, orbID, r); err != nil && ctx.Err() == nil {
			slog.Warn("github: 记入出站代理读到的 CI 失败", "orb", orbID, "kind", r.Kind, "err", err)
		}
	}) {
		slog.Warn("github: 任务队列已满，跳过出站代理读到的 CI", "orb", orbID, "kind", r.Kind)
	}
}

// recordCIRead 按上面的规则核对一次 CI 读取，把能证明的检查运行记入线程在该 PR 上的已知集合。
func (s *Service) recordCIRead(ctx context.Context, orbID string, r egress.CIRead) error {
	if r.Status != http.StatusOK {
		return nil
	}
	sha, keys, ok := parseCIRead(r)
	if !ok || len(keys) == 0 {
		return nil
	}
	tid := s.orbThread(ctx, orbID)
	if tid == nil {
		return nil
	}
	pull, ok, err := s.ciReadPull(ctx, *tid, r, sha)
	if err != nil || !ok {
		return err
	}
	if r.Kind == egress.CIReadPullChecks {
		// 已知的不必再核对（gh pr checks --watch 每轮都带着同样的已完成项）
		known, err := s.st.Q.ListGithubSeenKeys(ctx, db.ListGithubSeenKeysParams{ThreadID: *tid, RepoID: pull.RepoID, Number: pull.Number, Keys: keys})
		if err != nil {
			return err
		}
		keys = slices.DeleteFunc(keys, func(k string) bool { return slices.Contains(known, k) })
		if len(keys) == 0 {
			return nil
		}
		if keys, err = s.onHeadCommit(ctx, *tid, pull, keys); err != nil || len(keys) == 0 {
			return err
		}
	}
	s.markSeen(ctx, *tid, pull.RepoID, pull.Number, pull.HeadSha, seenEgress, keys)
	return nil
}

// ciReadPull 在线程未取消关联的打开 PR 里找响应对应的那一个：恰好一个时 ok 为真。REST 另要求 PR 的头提交等于响应的提交 sha。
func (s *Service) ciReadPull(ctx context.Context, threadID string, r egress.CIRead, sha string) (db.GithubPull, bool, error) {
	links, err := s.st.Q.ListThreadPulls(ctx, threadID)
	if err != nil {
		return db.GithubPull{}, false, err
	}
	var hit *db.GithubPull
	for _, l := range links {
		if l.State != "open" {
			continue
		}
		match := false
		switch {
		case r.Kind == egress.CIReadPullChecks && r.PullNodeID != "":
			// 查不到节点 id 的关联跳过：节点 id 唯一，它不会与别的 PR 混淆；若它正是响应对应的 PR，只是这次不记
			id, err := s.pullNodeID(ctx, threadID, l.RepoID, l.Number, l.RepoFullName)
			if err != nil {
				slog.Info("github: 取 PR 节点 id 失败，跳过该关联", "thread", threadID, "number", l.Number, "err", err)
				continue
			}
			match = id == r.PullNodeID
		case r.Kind == egress.CIReadPullChecks:
			match = strings.EqualFold(l.RepoFullName, r.Repo) && l.Number == r.Number
		default:
			match = strings.EqualFold(l.RepoFullName, r.Repo)
		}
		if !match {
			continue
		}
		p, err := s.st.Q.GetGithubPull(ctx, db.GetGithubPullParams{RepoID: l.RepoID, Number: l.Number})
		if err != nil {
			return db.GithubPull{}, false, err
		}
		if p.State != "open" || (sha != "" && p.HeadSha != sha) {
			continue
		}
		if hit != nil {
			return db.GithubPull{}, false, nil
		}
		hit = &p
	}
	if hit == nil {
		return db.GithubPull{}, false, nil
	}
	return *hit, true, nil
}

// pullNodeID 取 PR 的 node id（进程内缓存；未命中时以线程在该仓库的槽位读 REST 的 PR）。
func (s *Service) pullNodeID(ctx context.Context, threadID string, repoID, number int64, repo string) (string, error) {
	k := pullKey{repoID, number}
	if v, ok := s.pullNodes.Load(k); ok {
		return v.(string), nil
	}
	slot, err := s.repoSlot(ctx, repoID, threadID)
	if err != nil {
		return "", err
	}
	var pr struct {
		NodeID string `json:"node_id"`
	}
	if err := s.callAs(ctx, slot, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", repo, number), nil, &pr); err != nil {
		return "", err
	}
	if pr.NodeID == "" {
		return "", fmt.Errorf("github: %s#%d 的响应没有 node_id", repo, number)
	}
	s.pullNodes.Store(k, pr.NodeID)
	return pr.NodeID, nil
}

// onHeadCommit 只留下 PR 头提交上确实存在的检查运行（GraphQL 的响应不带提交，以此证明它们属于 github_pulls.head_sha）。
// 以线程在该仓库的槽位翻头提交的 check-runs（filter=all，含被重跑取代的运行），至多 ciReadPages 页。
func (s *Service) onHeadCommit(ctx context.Context, threadID string, pull db.GithubPull, keys []string) ([]string, error) {
	slot, err := s.repoSlot(ctx, pull.RepoID, threadID)
	if err != nil {
		return nil, err
	}
	onHead := map[string]bool{}
	for page, got := 1, 0; page <= ciReadPages; page++ {
		var runs struct {
			TotalCount int `json:"total_count"`
			CheckRuns  []struct {
				ID int64 `json:"id"`
			} `json:"check_runs"`
		}
		path := fmt.Sprintf("/repos/%s/commits/%s/check-runs?filter=all&per_page=100&page=%d", pull.RepoFullName, pull.HeadSha, page)
		if err := s.callAs(ctx, slot, http.MethodGet, path, nil, &runs); err != nil {
			return nil, err
		}
		for _, c := range runs.CheckRuns {
			onHead[checkRunKey(c.ID)] = true
		}
		got += len(runs.CheckRuns)
		if len(runs.CheckRuns) == 0 || got >= runs.TotalCount {
			break
		}
	}
	return slices.DeleteFunc(keys, func(k string) bool { return !onHead[k] }), nil
}

// ---------- 响应解析 ----------

// parseCIRead 解析一次 CI 读取的响应：sha 是响应对应的提交（GraphQL 为空），keys 是带最终结论的检查运行。
// ok 为假表示不能证明完整覆盖（解析失败、分页未全、提交不唯一）。
func parseCIRead(r egress.CIRead) (sha string, keys []string, ok bool) {
	switch r.Kind {
	case egress.CIReadPullChecks:
		keys, ok = parsePullChecks(r.Body, r.Path)
		return "", keys, ok
	case egress.CIReadJobs:
		var v struct {
			TotalCount *int        `json:"total_count"`
			Jobs       []ciReadRun `json:"jobs"`
		}
		if json.Unmarshal(r.Body, &v) != nil || v.TotalCount == nil || len(v.Jobs) != *v.TotalCount {
			return "", nil, false
		}
		return ciRunKeys(v.Jobs, true)
	case egress.CIReadCheckRuns:
		var v struct {
			TotalCount *int        `json:"total_count"`
			CheckRuns  []ciReadRun `json:"check_runs"`
		}
		if json.Unmarshal(r.Body, &v) != nil || v.TotalCount == nil || len(v.CheckRuns) != *v.TotalCount {
			return "", nil, false
		}
		return ciRunKeys(v.CheckRuns, false)
	case egress.CIReadJob, egress.CIReadCheckRun:
		var v ciReadRun
		if json.Unmarshal(r.Body, &v) != nil {
			return "", nil, false
		}
		return ciRunKeys([]ciReadRun{v}, r.Kind == egress.CIReadJob)
	case egress.CIReadStatus:
		var v struct {
			SHA        string `json:"sha"`
			TotalCount *int   `json:"total_count"`
			Statuses   []struct {
				ID    int64  `json:"id"`
				State string `json:"state"`
			} `json:"statuses"`
		}
		if json.Unmarshal(r.Body, &v) != nil || v.SHA == "" || v.TotalCount == nil || len(v.Statuses) != *v.TotalCount {
			return "", nil, false
		}
		for _, st := range v.Statuses {
			if st.ID > 0 && (st.State == "success" || st.State == "failure" || st.State == "error") {
				keys = append(keys, statusKey(st.ID))
			}
		}
		return v.SHA, keys, true
	}
	return "", nil, false
}

// ciReadRun 是 REST 的 check run 或 Actions job（job id 即 check run id，check_run_url 指向同一个检查运行）。
type ciReadRun struct {
	ID          int64   `json:"id"`
	HeadSHA     string  `json:"head_sha"`
	Status      string  `json:"status"`
	Conclusion  *string `json:"conclusion"`
	CheckRunURL string  `json:"check_run_url"`
}

// ciRunKeys 取已完成项的键；全部项必须带同一个 head_sha（一次响应只对应一个提交）。job 的键取 check_run_url 末尾的 id，
// 没有该字段时取 job id；check_run_url 认不出时整个响应不记。
func ciRunKeys(runs []ciReadRun, job bool) (sha string, keys []string, ok bool) {
	for _, c := range runs {
		if c.HeadSHA == "" || (sha != "" && c.HeadSHA != sha) || c.ID <= 0 {
			return "", nil, false
		}
		sha = c.HeadSHA
		id := c.ID
		if job && c.CheckRunURL != "" {
			m := checkRunURLID.FindStringSubmatch(c.CheckRunURL)
			if m == nil {
				return "", nil, false
			}
			if id, _ = strconv.ParseInt(m[1], 10, 64); id <= 0 {
				return "", nil, false
			}
		}
		if c.Status == "completed" && c.Conclusion != nil && *c.Conclusion != "" {
			keys = append(keys, checkRunKey(id))
		}
	}
	return sha, keys, true
}

// parsePullChecks 解析 GraphQL 的 PR 检查：沿 path 找到 commits(last: 1)，其 nodes 恰好一个，contexts 的
// pageInfo.hasNextPage 为 false；取已完成的 CheckRun（databaseId，或 Actions 的 detailsUrl 里的 job id）。
// StatusContext 没有可映射的 id，不取。头提交还没有任何检查（statusCheckRollup 为 null）时没有可记的项。
func parsePullChecks(body []byte, path []string) ([]string, bool) {
	var resp struct {
		Data   json.RawMessage `json:"data"`
		Errors json.RawMessage `json:"errors"`
	}
	if json.Unmarshal(body, &resp) != nil || (len(resp.Errors) > 0 && string(resp.Errors) != "null") {
		return nil, false
	}
	cur := resp.Data
	for _, k := range path {
		var m map[string]json.RawMessage
		if json.Unmarshal(cur, &m) != nil {
			return nil, false
		}
		var ok bool
		if cur, ok = m[k]; !ok {
			return nil, false
		}
	}
	var conn struct {
		Nodes []struct {
			Commit *struct {
				StatusCheckRollup *struct {
					Contexts *struct {
						Nodes []struct {
							Typename   string  `json:"__typename"`
							Status     string  `json:"status"`
							Conclusion *string `json:"conclusion"`
							DatabaseID int64   `json:"databaseId"`
							DetailsURL string  `json:"detailsUrl"`
						} `json:"nodes"`
						PageInfo *struct {
							HasNextPage *bool `json:"hasNextPage"`
						} `json:"pageInfo"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	}
	if json.Unmarshal(cur, &conn) != nil || len(conn.Nodes) != 1 || conn.Nodes[0].Commit == nil {
		return nil, false
	}
	rollup := conn.Nodes[0].Commit.StatusCheckRollup
	if rollup == nil {
		return nil, true
	}
	ctxs := rollup.Contexts
	if ctxs == nil || ctxs.PageInfo == nil || ctxs.PageInfo.HasNextPage == nil || *ctxs.PageInfo.HasNextPage {
		return nil, false
	}
	var keys []string
	for _, n := range ctxs.Nodes {
		if n.Typename != "CheckRun" || n.Status != "COMPLETED" || n.Conclusion == nil || *n.Conclusion == "" {
			continue
		}
		id := n.DatabaseID
		if id <= 0 {
			m := actionsJobURL.FindStringSubmatch(n.DetailsURL)
			if m == nil {
				continue
			}
			id, _ = strconv.ParseInt(m[1], 10, 64)
		}
		if id > 0 {
			keys = append(keys, checkRunKey(id))
		}
	}
	return keys, true
}
