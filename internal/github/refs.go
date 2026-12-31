package github

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

type loginPayload struct {
	Login string `json:"login"`
}

// issuePayload 是 REST / webhook 里的 issue（PR 的 issue 视图带 pull_request）。
type issuePayload struct {
	Number      int64  `json:"number"`
	Title       string `json:"title"`
	State       string `json:"state"`
	HTMLURL     string `json:"html_url"`
	UpdatedAt   string `json:"updated_at"`
	PullRequest *struct {
		MergedAt *string `json:"merged_at"`
	} `json:"pull_request"`
}

// pullPayload 是 REST / webhook 里的 pull_request。
type pullPayload struct {
	Number   int64         `json:"number"`
	Title    string        `json:"title"`
	Body     *string       `json:"body"`
	State    string        `json:"state"`
	Draft    bool          `json:"draft"`
	Merged   bool          `json:"merged"`
	MergedAt *string       `json:"merged_at"`
	HTMLURL  string        `json:"html_url"`
	User     loginPayload  `json:"user"`
	Head     branchPayload `json:"head"`
	Base     branchPayload `json:"base"`
}

type branchPayload struct {
	Ref  string `json:"ref"`
	SHA  string `json:"sha"`
	Repo *struct {
		ID       int64  `json:"id"`
		FullName string `json:"full_name"`
	} `json:"repo"`
}

// merged 报告 PR 是否已合并（webhook 与 REST 都带 merged_at；部分载荷没有 merged）。
func (p pullPayload) merged() bool { return p.Merged || p.MergedAt != nil && *p.MergedAt != "" }

// githubTimeMs 把 GitHub 的 RFC 3339 时间解析成毫秒；空或无法解析返回 0。
func githubTimeMs(v string) int64 {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}

// boundRepo 读已绑定的项目，返回其 `owner/repo`（调用方以我的账号读取）；未绑定 → github_not_bound。
func (s *Service) boundRepo(ctx context.Context, projectID string) (string, error) {
	prj, err := s.st.Q.GetProject(ctx, projectID)
	if err != nil {
		if isNoRows(err) {
			return "", errf("not_found", "project not found")
		}
		return "", err
	}
	return s.projectRepo(prj)
}

// projectRepo 返回已绑定项目的 `owner/repo`（交互路径一律以我的账号读取）；未绑定 → github_not_bound。
func (s *Service) projectRepo(prj db.Project) (string, error) {
	full, ok := githubRepoPath(prj.RepoUrl)
	if !ok || prj.GithubRepoID == nil || prj.GithubBindStatus != nil {
		return "", errf("github_not_bound", "project is not bound to a GitHub repository")
	}
	return full, nil
}

// ListRefs 列出已绑定项目仓库的 issue / PR 候选：q 为空取最近更新的打开项，全是数字按编号取，否则搜索。
func (s *Service) ListRefs(ctx context.Context, projectID, q string) ([]apigen.GitHubRef, error) {
	full, err := s.boundRepo(ctx, projectID)
	if err != nil {
		return nil, err
	}
	q = strings.TrimSpace(q)
	var items []issuePayload
	switch {
	case q == "":
		err = s.callAs(ctx, slotUser, http.MethodGet, "/repos/"+full+"/issues?state=open&sort=updated&direction=desc&per_page=20", nil, &items)
	case isDigits(q):
		var it issuePayload
		err = s.callAs(ctx, slotUser, http.MethodGet, "/repos/"+full+"/issues/"+q, nil, &it)
		if isStatus(err, http.StatusNotFound) {
			return []apigen.GitHubRef{}, nil
		}
		items = []issuePayload{it}
	default:
		var res struct {
			Items []issuePayload `json:"items"`
		}
		err = s.callAs(ctx, slotUser, http.MethodGet, "/search/issues?q="+url.QueryEscape(q+" repo:"+full)+"&sort=updated&order=desc&per_page=20", nil, &res)
		items = res.Items
	}
	if err != nil {
		return nil, err
	}
	out := make([]apigen.GitHubRef, 0, len(items))
	for _, it := range items {
		out = append(out, refAPI(it))
	}
	return out, nil
}

func isDigits(v string) bool {
	if v == "" {
		return false
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func refAPI(it issuePayload) apigen.GitHubRef {
	ref := apigen.GitHubRef{
		Number: it.Number, Kind: apigen.Issue, Title: it.Title, State: apigen.GitHubRefState(it.State),
		URL: it.HTMLURL, UpdatedAt: githubTimeMs(it.UpdatedAt),
	}
	if it.PullRequest != nil {
		ref.Kind = apigen.Pull
		if it.PullRequest.MergedAt != nil && *it.PullRequest.MergedAt != "" {
			ref.State = apigen.GitHubRefStateMerged
		}
	}
	return ref
}
