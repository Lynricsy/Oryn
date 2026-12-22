package github

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// PR 详情（页头徽标的「详情」）：现查 PR 的头提交、失败的检查与未解决的评审会话，以及头提交上某个 Actions job 的日志末尾。
// 全部只读、不落库，也不记入线程的已知集合（那是给 agent 的 CI 回流去重用的）。

const (
	// pullMaxFailures 是每个提交至多列出的失败检查数；pullStepJobs 是其中至多查失败步骤的 Actions job 数（每个一次请求）。
	pullMaxFailures = 20
	pullStepJobs    = 10
	// pullThreadPages 是评审会话至多翻页数（每页 100）；pullMaxThreads 是至多列出的未解决会话数。
	pullThreadPages = 3
	pullMaxThreads  = 50
	// pullBodyMax 是每条评审意见正文的截断长度（字符）。
	pullBodyMax = 4000
	// pullLogLines / pullLogBytes 是一次给出的日志末尾上限。
	pullLogLines = 60
	pullLogBytes = 16 << 10
)

const pullOverviewQuery = `query($owner: String!, $name: String!, $number: Int!, $after: String) {
  repository(owner: $owner, name: $name) {
    pullRequest(number: $number) {
      commits(last: 20) { nodes { commit { oid statusCheckRollup { state } } } }
      reviewThreads(first: 100, after: $after) {
        pageInfo { hasNextPage endCursor }
        nodes {
          id isResolved isOutdated path line originalLine
          comments(first: 1) { totalCount nodes { author { login } body url createdAt } }
        }
      }
    }
  }
}`

type pullOverview struct {
	Repository struct {
		PullRequest struct {
			Commits struct {
				Nodes []struct {
					Commit struct {
						OID               string `json:"oid"`
						StatusCheckRollup *struct {
							State string `json:"state"`
						} `json:"statusCheckRollup"`
					} `json:"commit"`
				} `json:"nodes"`
			} `json:"commits"`
			ReviewThreads struct {
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
				Nodes []struct {
					ID           string `json:"id"`
					IsResolved   bool   `json:"isResolved"`
					IsOutdated   bool   `json:"isOutdated"`
					Path         string `json:"path"`
					Line         *int   `json:"line"`
					OriginalLine *int   `json:"originalLine"`
					Comments     struct {
						TotalCount int `json:"totalCount"`
						Nodes      []struct {
							Author *struct {
								Login string `json:"login"`
							} `json:"author"`
							Body      string  `json:"body"`
							URL       string  `json:"url"`
							CreatedAt *string `json:"createdAt"`
						} `json:"nodes"`
					} `json:"comments"`
				} `json:"nodes"`
			} `json:"reviewThreads"`
		} `json:"pullRequest"`
	} `json:"repository"`
}

// linkedPullTarget 定位线程未取消关联的 PR。与 ciTarget 不同，没有关联时不退回线程项目的仓库：
// 这里的接口只给出线程自己的 PR。
func (s *Service) linkedPullTarget(ctx context.Context, threadID, repo string, number int64) (ciTarget, error) {
	links, err := s.st.Q.ListThreadPullLinksByNumber(ctx, db.ListThreadPullLinksByNumberParams{ThreadID: threadID, Number: number})
	if err != nil {
		return ciTarget{}, err
	}
	if len(links) == 0 {
		return ciTarget{}, errf("not_found", "pull request is not linked to this thread")
	}
	return s.ciTarget(ctx, threadID, repo, number)
}

// pullReadErr 把「GitHub 账号读不到」的上游错误换成 403 github_forbidden；其余原样返回。
func pullReadErr(err error) error {
	switch errKind(err) {
	case kindNotFound, kindOrgRestricted, kindSSORequired:
		return &Error{Status: http.StatusForbidden, Code: "github_forbidden", Message: "the connected GitHub account cannot read this pull request: " + err.Error()}
	}
	return err
}

// PullDetail 实现 `GET /api/v1/threads/{id}/github/pulls/{number}`。
func (s *Service) PullDetail(ctx context.Context, threadID, repo string, number int64) (apigen.GitHubPullDetail, error) {
	var out apigen.GitHubPullDetail
	tgt, err := s.linkedPullTarget(ctx, threadID, repo, number)
	if err != nil {
		return out, err
	}
	snap, err := s.ciSnapshot(ctx, tgt)
	if err != nil {
		return out, pullReadErr(err)
	}
	d := snap.d
	head := commitChecksView(d)
	var earlier *apigen.GitHubCommitChecks
	var reviews apigen.GitHubOpenReviews

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(4)
	g.Go(func() error {
		var failedSHA string
		var err error
		if reviews, failedSHA, err = s.pullOverview(gctx, tgt, d.HeadSHA); err != nil || failedSHA == "" {
			return err
		}
		checks, complete, err := s.commitChecks(gctx, tgt.slot, tgt.full, failedSHA, nil)
		if err != nil {
			return err
		}
		old := ciStatusDetails{HeadSHA: failedSHA, Checks: checks, Incomplete: !complete}
		summarizeChecks(&old)
		v := commitChecksView(old)
		for i := range v.Failures {
			v.Failures[i].JobID = nil // 过时的结果只供参考，不给读日志的入口
		}
		earlier = &v
		return nil
	})
	jobs := 0
	for i := range head.Failures {
		f := &head.Failures[i]
		if f.JobID == nil {
			continue
		}
		if jobs++; jobs > pullStepJobs {
			break
		}
		g.Go(func() error {
			var j struct {
				jobPayload
				WorkflowName string `json:"workflow_name"`
			}
			// 步骤名只是补充：单个 job 查不到（刚被重跑、已清理）时留空，不让整个详情失败
			if s.callAs(gctx, tgt.slot, http.MethodGet, fmt.Sprintf("/repos/%s/actions/jobs/%d", tgt.full, *f.JobID), nil, &j) != nil {
				return nil
			}
			f.Workflow = strPtr(j.WorkflowName)
			for _, st := range j.Steps {
				if st.Conclusion != nil && failedConclusions[*st.Conclusion] {
					f.Steps = append(f.Steps, st.Name)
				}
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return out, pullReadErr(err)
	}
	commits := []apigen.GitHubCommitChecks{head}
	if earlier != nil && earlier.FailureCount > 0 {
		commits = append(commits, *earlier)
	}
	return apigen.GitHubPullDetail{
		Repo: d.Repo, Number: d.Number, Title: d.Title, URL: d.URL, State: apigen.GitHubPullDetailState(d.PRState),
		HeadSha: d.HeadSHA, Commits: commits, Reviews: reviews,
	}, nil
}

// commitChecksView 取一个提交的总体状态与失败的检查（d.Checks 已把失败的排在最前）。
func commitChecksView(d ciStatusDetails) apigen.GitHubCommitChecks {
	v := apigen.GitHubCommitChecks{
		Sha: d.HeadSHA, State: apigen.GitHubCommitChecksState(d.State), FailureCount: d.Counts.Failure, Failures: []apigen.GitHubFailedCheck{},
	}
	for _, c := range d.Checks[:min(d.Counts.Failure, pullMaxFailures)] {
		f := apigen.GitHubFailedCheck{ID: c.ID, Name: c.Name, Conclusion: c.Conclusion, URL: c.URL, Steps: []string{}}
		if c.job != 0 {
			f.JobID = &c.job
		}
		v.Failures = append(v.Failures, f)
	}
	return v
}

// pullOverview 列出未解决的评审会话，并给出头提交之前最近一个 CI 失败的提交（没有时为空串）。
func (s *Service) pullOverview(ctx context.Context, tgt ciTarget, head string) (reviews apigen.GitHubOpenReviews, failedSHA string, err error) {
	reviews.Threads = []apigen.GitHubReviewThread{}
	owner, name, _ := strings.Cut(tgt.full, "/")
	vars := map[string]any{"owner": owner, "name": name, "number": tgt.number}
	for page := 1; ; page++ {
		var out pullOverview
		if err := s.graphql(ctx, tgt.slot, pullOverviewQuery, vars, &out); err != nil {
			if !IsUpstream(err) {
				err = errf("github_upstream", err.Error()) // 2xx 但带 errors 的 GraphQL 响应
			}
			return reviews, "", err
		}
		pr := out.Repository.PullRequest
		if page == 1 {
			for _, n := range pr.Commits.Nodes { // 旧 → 新，留下最后一个
				if r := n.Commit.StatusCheckRollup; r != nil && rollupState(r.State) == "failure" && !strings.EqualFold(n.Commit.OID, head) {
					failedSHA = strings.ToLower(n.Commit.OID)
				}
			}
		}
		for _, t := range pr.ReviewThreads.Nodes {
			if t.IsResolved || len(t.Comments.Nodes) == 0 {
				continue
			}
			reviews.Total++
			if len(reviews.Threads) == pullMaxThreads {
				continue
			}
			c := t.Comments.Nodes[0]
			author := "ghost" // 与 GitHub 对已删除账号的显示一致
			if c.Author != nil {
				author = c.Author.Login
			}
			reviews.Threads = append(reviews.Threads, apigen.GitHubReviewThread{
				ID: t.ID, Path: t.Path, Line: cmp.Or(t.Line, t.OriginalLine), Outdated: t.IsOutdated, Author: author,
				Body: clip(c.Body, pullBodyMax), URL: c.URL, CreatedAt: parseMs(c.CreatedAt), Replies: t.Comments.TotalCount - 1,
			})
		}
		if !pr.ReviewThreads.PageInfo.HasNextPage {
			return reviews, failedSHA, nil
		}
		if page == pullThreadPages {
			reviews.Incomplete = true
			return reviews, failedSHA, nil
		}
		vars["after"] = pr.ReviewThreads.PageInfo.EndCursor
	}
}

// PullJobLog 实现 `GET /api/v1/threads/{id}/github/pulls/{number}/jobs/{jobId}/log`。只给 PR 现在的头提交上的 job：
// 检查运行 id 就是 job id，它的 head_sha 不是头提交时回 409 check_outdated，旧提交的日志不会被拿去分析新提交。
func (s *Service) PullJobLog(ctx context.Context, threadID, repo string, number, jobID int64) (apigen.GitHubJobLog, error) {
	var out apigen.GitHubJobLog
	tgt, err := s.linkedPullTarget(ctx, threadID, repo, number)
	if err != nil {
		return out, err
	}
	var pr struct {
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := s.callAs(ctx, tgt.slot, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", tgt.full, tgt.number), nil, &pr); err != nil {
		return out, pullReadErr(err)
	}
	unavailable := &Error{Status: http.StatusNotFound, Code: "log_unavailable", Message: "the job log is not available: it expired, was deleted, or the connected GitHub account may not download it"}
	var run struct {
		HeadSHA string `json:"head_sha"`
	}
	if err := s.callAs(ctx, tgt.slot, http.MethodGet, fmt.Sprintf("/repos/%s/check-runs/%d", tgt.full, jobID), nil, &run); err != nil {
		if isStatus(err, http.StatusNotFound) {
			return out, unavailable
		}
		return out, err
	}
	if !strings.EqualFold(run.HeadSHA, pr.Head.SHA) {
		return out, &Error{Status: http.StatusConflict, Code: "check_outdated", Message: "the check does not belong to the current head commit"}
	}
	tail, cut, err := s.ciJobLogTail(ctx, tgt.slot, tgt.full, jobID, pullLogLines, pullLogBytes)
	switch {
	case errors.Is(err, errJobLogTooLarge):
		return out, &Error{Status: http.StatusUnprocessableEntity, Code: "log_too_large", Message: err.Error()}
	case isStatus(err, http.StatusNotFound), isStatus(err, http.StatusGone), isStatus(err, http.StatusForbidden):
		return out, unavailable
	case err != nil:
		return out, err
	}
	return apigen.GitHubJobLog{HeadSha: strings.ToLower(pr.Head.SHA), Tail: tail, Truncated: cut}, nil
}
