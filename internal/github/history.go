package github

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/github/ghhistory"
)

// mergedPullsQuery 取一页已经合入的 PR：头尾两个提交的时间，以及最后那个提交的检查各自跑完的时间。
const mergedPullsQuery = `query($owner:String!,$name:String!,$after:String){repository(owner:$owner,name:$name){pullRequests(states:MERGED,first:50,after:$after,orderBy:{field:UPDATED_AT,direction:DESC}){pageInfo{hasNextPage endCursor} nodes{number createdAt mergedAt headRefName first:commits(first:1){nodes{commit{committedDate}}} last:commits(last:1){nodes{commit{committedDate statusCheckRollup{contexts(first:100){nodes{... on CheckRun{conclusion completedAt} ... on StatusContext{createdAt}}}}}}}}}}}`

// projectRepoName 返回项目的 GitHub 仓库 `owner/name`；不在 github.com 时 ok 为 false。
func (s *Service) projectRepoName(ctx context.Context, projectID string) (string, bool, error) {
	prj, err := s.st.Q.GetProject(ctx, projectID)
	if err != nil {
		return "", false, err
	}
	full, ok := githubRepoPath(prj.RepoUrl)
	return full, ok, nil
}

// MergedPulls 取一页已经合入的 PR，最近有动静的在前；next 为空说明没有下一页。仓库不在 github.com 时 ok 为 false。
func (s *Service) MergedPulls(ctx context.Context, projectID, after string) (pulls []ghhistory.Pull, next string, ok bool, err error) {
	full, ok, err := s.projectRepoName(ctx, projectID)
	if err != nil || !ok {
		return nil, "", false, err
	}
	owner, name, _ := strings.Cut(full, "/")
	vars := map[string]any{"owner": owner, "name": name}
	if after != "" {
		vars["after"] = after
	}
	type commits struct {
		Nodes []struct {
			Commit struct {
				CommittedDate string `json:"committedDate"`
				Rollup        *struct {
					Contexts struct {
						Nodes []struct {
							Conclusion  string `json:"conclusion"`
							CompletedAt string `json:"completedAt"`
							CreatedAt   string `json:"createdAt"`
						} `json:"nodes"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	}
	var out struct {
		Repository *struct {
			Pulls struct {
				PageInfo struct {
					HasNextPage bool   `json:"hasNextPage"`
					EndCursor   string `json:"endCursor"`
				} `json:"pageInfo"`
				Nodes []struct {
					Number    int     `json:"number"`
					CreatedAt string  `json:"createdAt"`
					MergedAt  string  `json:"mergedAt"`
					Branch    string  `json:"headRefName"`
					First     commits `json:"first"`
					Last      commits `json:"last"`
				} `json:"nodes"`
			} `json:"pullRequests"`
		} `json:"repository"`
	}
	if err := s.graphql(ctx, slotUser, mergedPullsQuery, vars, &out); err != nil {
		return nil, "", true, err
	}
	if out.Repository == nil {
		return nil, "", true, nil
	}
	for _, n := range out.Repository.Pulls.Nodes {
		if len(n.First.Nodes) == 0 || len(n.Last.Nodes) == 0 {
			continue
		}
		last := n.Last.Nodes[0].Commit
		p := ghhistory.Pull{
			Number: n.Number, Branch: n.Branch, Opened: githubTimeMs(n.CreatedAt), Merged: githubTimeMs(n.MergedAt),
			First: githubTimeMs(n.First.Nodes[0].Commit.CommittedDate), Pushed: githubTimeMs(last.CommittedDate),
		}
		if last.Rollup != nil {
			for _, c := range last.Rollup.Contexts.Nodes {
				// 跳过的检查不花时间；合入之后才跑完的不是在等它
				at := githubTimeMs(cmp.Or(c.CompletedAt, c.CreatedAt))
				if c.Conclusion != "SKIPPED" && at <= p.Merged {
					p.Checked = max(p.Checked, at)
				}
			}
		}
		pulls = append(pulls, p)
	}
	if out.Repository.Pulls.PageInfo.HasNextPage {
		next = out.Repository.Pulls.PageInfo.EndCursor
	}
	return pulls, next, true, nil
}

// FinishedRuns 取一页跑完的工作流（新的在前，不带各项检查），只要成功、失败和取消的（取消之前跑完的检查照样是结果）；more 说明后面还有。
func (s *Service) FinishedRuns(ctx context.Context, projectID string, page int) (runs []ghhistory.Run, more bool, err error) {
	full, ok, err := s.projectRepoName(ctx, projectID)
	if err != nil || !ok {
		return nil, false, err
	}
	const perPage = 100
	var out struct {
		Runs []struct {
			ID         int64  `json:"id"`
			Attempt    int    `json:"run_attempt"`
			Branch     string `json:"head_branch"`
			Conclusion string `json:"conclusion"`
			CreatedAt  string `json:"created_at"`
		} `json:"workflow_runs"`
	}
	q := url.Values{"status": {"completed"}, "per_page": {fmt.Sprint(perPage)}, "page": {fmt.Sprint(page)}}
	if err := s.callAs(ctx, slotUser, http.MethodGet, "/repos/"+full+"/actions/runs?"+q.Encode(), nil, &out); err != nil {
		return nil, false, err
	}
	for _, r := range out.Runs {
		if slices.Contains([]string{"success", "failure", "cancelled"}, r.Conclusion) {
			runs = append(runs, ghhistory.Run{ID: r.ID, Attempt: r.Attempt, Branch: r.Branch, At: githubTimeMs(r.CreatedAt)})
		}
	}
	return runs, len(out.Runs) == perPage, nil
}

// RunJobs 取一次运行的各项检查，含重跑之前的；跳过和取消的不算。
func (s *Service) RunJobs(ctx context.Context, projectID string, runID int64) ([]ghhistory.Job, error) {
	full, ok, err := s.projectRepoName(ctx, projectID)
	if err != nil || !ok {
		return nil, err
	}
	var out struct {
		Jobs []struct {
			Name        string `json:"name"`
			Attempt     int    `json:"run_attempt"`
			Conclusion  string `json:"conclusion"`
			StartedAt   string `json:"started_at"`
			CompletedAt string `json:"completed_at"`
		} `json:"jobs"`
	}
	if err := s.callAs(ctx, slotUser, http.MethodGet, fmt.Sprintf("/repos/%s/actions/runs/%d/jobs?filter=all&per_page=100", full, runID), nil, &out); err != nil {
		return nil, err
	}
	jobs := []ghhistory.Job{}
	for _, j := range out.Jobs {
		start, end := githubTimeMs(j.StartedAt), githubTimeMs(j.CompletedAt)
		if j.Conclusion != "success" && j.Conclusion != "failure" || start == 0 || end < start {
			continue
		}
		jobs = append(jobs, ghhistory.Job{Name: j.Name, Attempt: j.Attempt, Failed: j.Conclusion == "failure", Seconds: int((end - start) / 1000)})
	}
	return jobs, nil
}
