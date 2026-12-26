package github

import (
	"context"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// branchPullsPages 限制查多少页分支，一页 100 个（最近有提交的在前）。
const branchPullsPages = 5

// branchPullsQuery 取各分支最近的一个 PR、是否有冲突，以及头提交的检查按结果各有几项。
const branchPullsQuery = `query($owner:String!,$name:String!,$after:String){repository(owner:$owner,name:$name){refs(refPrefix:"refs/heads/",first:100,after:$after,orderBy:{field:TAG_COMMIT_DATE,direction:DESC}){pageInfo{hasNextPage endCursor} nodes{name associatedPullRequests(first:1,orderBy:{field:CREATED_AT,direction:DESC}){nodes{number title state isDraft url mergeable commits(last:1){nodes{commit{statusCheckRollup{state contexts(first:1){checkRunCountsByState{state count} statusContextCountsByState{state count}}}}}}}}}}}}`

type stateCount struct {
	State string `json:"state"`
	Count int    `json:"count"`
}

// BranchPulls 以用户身份查项目仓库（须在 github.com）各分支最近的一个 PR，按分支名。项目不存在或仓库不在 github.com 时返回
// (nil, nil)；身份未连接、仓库不可读等返回错误。
func (s *Service) BranchPulls(ctx context.Context, projectID string) (map[string]apigen.ProjectRepoPull, error) {
	prj, err := s.st.Q.GetProject(ctx, projectID)
	if err != nil {
		if isNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	full, ok := githubRepoPath(prj.RepoUrl)
	if !ok {
		return nil, nil
	}
	owner, name, _ := strings.Cut(full, "/")
	pulls := map[string]apigen.ProjectRepoPull{}
	vars := map[string]any{"owner": owner, "name": name}
	for range branchPullsPages {
		var out struct {
			Repository *struct {
				Refs struct {
					PageInfo struct {
						HasNextPage bool   `json:"hasNextPage"`
						EndCursor   string `json:"endCursor"`
					} `json:"pageInfo"`
					Nodes []struct {
						Name  string `json:"name"`
						Pulls struct {
							Nodes []branchPull `json:"nodes"`
						} `json:"associatedPullRequests"`
					} `json:"nodes"`
				} `json:"refs"`
			} `json:"repository"`
		}
		if err := s.graphql(ctx, slotUser, branchPullsQuery, vars, &out); err != nil {
			return nil, err
		}
		if out.Repository == nil {
			return pulls, nil
		}
		refs := out.Repository.Refs
		for _, n := range refs.Nodes {
			if len(n.Pulls.Nodes) > 0 {
				pulls[n.Name] = n.Pulls.Nodes[0].view()
			}
		}
		if !refs.PageInfo.HasNextPage {
			break
		}
		vars["after"] = refs.PageInfo.EndCursor
	}
	return pulls, nil
}

type branchPull struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	State     string `json:"state"`
	IsDraft   bool   `json:"isDraft"`
	URL       string `json:"url"`
	Mergeable string `json:"mergeable"`
	Commits   struct {
		Nodes []struct {
			Commit struct {
				Rollup *struct {
					State    string `json:"state"`
					Contexts struct {
						Runs     []stateCount `json:"checkRunCountsByState"`
						Statuses []stateCount `json:"statusContextCountsByState"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

func (p branchPull) view() apigen.ProjectRepoPull {
	v := apigen.ProjectRepoPull{Number: p.Number, Title: p.Title, State: apigen.ProjectRepoPullState(strings.ToLower(p.State)), Draft: p.IsDraft, URL: p.URL}
	switch p.Mergeable {
	case "CONFLICTING":
		v.Conflict = new(true)
	case "MERGEABLE":
		v.Conflict = new(false)
	}
	if len(p.Commits.Nodes) == 0 || p.Commits.Nodes[0].Commit.Rollup == nil {
		return v
	}
	r := p.Commits.Nodes[0].Commit.Rollup
	state := rollupState(r.State)
	if state == "" {
		return v
	}
	var passed, failed, pending int
	for _, c := range append(r.Contexts.Runs, r.Contexts.Statuses...) {
		switch c.State {
		case "SUCCESS":
			passed += c.Count
		case "NEUTRAL", "SKIPPED": // 没有实际跑，不计
		case "FAILURE", "ERROR", "CANCELLED", "TIMED_OUT", "STARTUP_FAILURE", "ACTION_REQUIRED", "STALE":
			failed += c.Count
		default:
			pending += c.Count
		}
	}
	v.Checks = &apigen.ProjectRepoChecks{State: apigen.ProjectRepoChecksState(state), Passed: &passed, Failed: &failed, Pending: &pending}
	return v
}

// releaseNotesQuery 取一个标签对应的 Release。
const releaseNotesQuery = `query($owner:String!,$name:String!,$tag:String!){repository(owner:$owner,name:$name){release(tagName:$tag){description url isDraft}}}`

// ReleaseNotes 以用户身份查项目仓库（须在 github.com）里标签 tag 的 Release 正文与页面地址；没有已发布的 Release 时都为空。
func (s *Service) ReleaseNotes(ctx context.Context, projectID, tag string) (body, url string, err error) {
	prj, err := s.st.Q.GetProject(ctx, projectID)
	if err != nil {
		if isNoRows(err) {
			return "", "", nil
		}
		return "", "", err
	}
	full, ok := githubRepoPath(prj.RepoUrl)
	if !ok {
		return "", "", nil
	}
	owner, name, _ := strings.Cut(full, "/")
	var out struct {
		Repository *struct {
			Release *struct {
				Description string `json:"description"`
				URL         string `json:"url"`
				IsDraft     bool   `json:"isDraft"`
			} `json:"release"`
		} `json:"repository"`
	}
	if err := s.graphql(ctx, slotUser, releaseNotesQuery, map[string]any{"owner": owner, "name": name, "tag": tag}, &out); err != nil {
		return "", "", err
	}
	if out.Repository == nil || out.Repository.Release == nil || out.Repository.Release.IsDraft {
		return "", "", nil
	}
	return out.Repository.Release.Description, out.Repository.Release.URL, nil
}
