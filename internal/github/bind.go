package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// maxPrevURLs 是 github_prev_urls 保留的旧地址个数上限。
const maxPrevURLs = 5

// githubRepoPath 取项目仓库地址里 github.com 的 `owner/repo`；不是恰好两段的 github.com 地址返回 false。
func githubRepoPath(repoURL *string) (string, bool) {
	if repoURL == nil {
		return "", false
	}
	host, path, ok := orbs.HTTPSRepo(*repoURL)
	if !ok || host != "github.com" || strings.Count(path, "/") != 1 {
		return "", false
	}
	return path, true
}

// ProjectGitHubAPI 是项目的 GitHub 绑定摘要：暂停时仍带原仓库编号和原因，但不再算作可用绑定。
// hook 是所绑仓库在 github_hooks 里的行（没有传 nil）：已绑定且仓库 id 一致时据此填 hookStatus，
// 映射与 `GET /api/v1/github/hooks`（Hooks）相同，两个接口看到的状态一致。
func ProjectGitHubAPI(p db.Project, hook *db.GithubHook) *apigen.ProjectGitHub {
	if p.GithubRepoID == nil && p.GithubBindStatus == nil {
		return nil
	}
	out := &apigen.ProjectGitHub{
		Listen: apigen.GitHubListen{Reviews: p.GithubListenReviews, Comments: p.GithubListenComments, Ci: p.GithubListenCi},
	}
	if p.GithubRepoID != nil {
		out.RepoID, out.Bound = *p.GithubRepoID, p.GithubBindStatus == nil
		if out.Bound && hook != nil && hook.RepoID == *p.GithubRepoID {
			st := apigen.GitHubHookStatus(hook.Status)
			out.HookStatus = &st
		}
	}
	if p.GithubBindStatus != nil {
		st := apigen.ProjectGitHubBindStatus(*p.GithubBindStatus)
		out.BindStatus = &st
	}
	if p.RepoUrl != nil {
		if _, path, ok := orbs.HTTPSRepo(*p.RepoUrl); ok {
			out.FullName = path
		}
	}
	return out
}

// BindProject 按项目的仓库地址绑定 GitHub 仓库（记录仓库 id）；仓库改名时跟随。我的账号未连接或待重新授权时不做任何事。
func (s *Service) BindProject(ctx context.Context, projectID string) error {
	prj, err := s.st.Q.GetProject(ctx, projectID)
	if err != nil {
		return err
	}
	changed, err := s.bind(ctx, prj)
	if changed {
		s.changed()
	}
	return err
}

// repoByID 只认 GitHub 的当前记录，不能用项目或事件里可能过期的名字代替。
func (s *Service) repoByID(ctx context.Context, id int64) (repoPayload, error) {
	var repo repoPayload
	if err := s.callAs(ctx, slotUser, http.MethodGet, repoIDPath(id), nil, &repo); err != nil {
		return repo, err
	}
	if repo.ID != id || repo.FullName == "" {
		return repo, fmt.Errorf("github: 仓库 %d 的返回信息不完整或编号不符", id)
	}
	return repo, nil
}

// CheckRepoSelection 在保存前核对主人从 GitHub 选择的仓库，列表里的名字可能已经过期。
func (s *Service) CheckRepoSelection(ctx context.Context, id int64, raw *string) (bool, error) {
	full, ok := githubRepoPath(raw)
	if !ok || id <= 0 {
		return false, nil
	}
	repo, err := s.repoByID(ctx, id)
	return strings.EqualFold(repo.FullName, full), err
}

// bind 仅首次绑定按名字查。已有编号就直接按编号查，旧名即使被重用也不会接触新仓库。
func (s *Service) bind(ctx context.Context, prj db.Project) (bool, error) {
	full, ok := githubRepoPath(prj.RepoUrl)
	if !ok {
		changed, err := s.saveBinding(ctx, prj, nil, nil, "")
		if changed {
			s.releaseHook(ctx, prj.GithubRepoID)
		}
		return changed, err
	}
	var repo repoPayload
	var err error
	if prj.GithubRepoID != nil {
		repo, err = s.repoByID(ctx, *prj.GithubRepoID)
	} else {
		err = s.callAs(ctx, slotUser, http.MethodGet, "/repos/"+full, nil, &repo)
	}
	if err != nil {
		var ge *Error
		switch kind := errKind(err); {
		case errors.As(err, &ge) && ge.Code == "github_identity_required":
			return false, nil
		case kind == kindRateLimited:
			return false, err
		case kind == kindNotFound || kind == kindOrgRestricted || kind == kindSSORequired:
			return s.saveBinding(ctx, prj, prj.GithubRepoID, &kind, "")
		case isStatus(err, http.StatusForbidden):
			return s.saveBinding(ctx, prj, prj.GithubRepoID, new(kindNotFound), "")
		}
		return false, err
	}
	if repo.ID <= 0 || repo.FullName == "" {
		return false, fmt.Errorf("github: 仓库 %s 信息不完整", full)
	}
	rename := ""
	if !strings.EqualFold(repo.FullName, full) {
		rename = repo.FullName
	}
	changed, err := s.saveBinding(ctx, prj, &repo.ID, nil, rename)
	if err != nil {
		return false, err
	}
	if _, herr := s.st.Q.GetGithubHook(ctx, repo.ID); changed || isNoRows(herr) {
		if err := s.ensureHook(ctx, repo.ID, repo.FullName); err != nil {
			slog.Warn("github: 建立仓库 hook 失败", "repo", repo.FullName, "err", err)
		}
	}
	return changed, nil
}

func sameBinding(p db.Project, id *int64, status *string) bool {
	return (p.GithubRepoID == nil) == (id == nil) && (id == nil || *p.GithubRepoID == *id) && deref(p.GithubBindStatus) == deref(status)
}

// saveBinding 在同一事务里改名和恢复绑定；查询期间主人换了仓库就丢弃旧结果。
func (s *Service) saveBinding(ctx context.Context, p db.Project, id *int64, status *string, rename string) (bool, error) {
	if rename == "" && sameBinding(p, id, status) {
		return false, nil
	}
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		cur, err := q.GetProject(ctx, p.ID)
		if err != nil {
			return err
		}
		if cur.UpdatedAt != p.UpdatedAt || !sameBinding(cur, p.GithubRepoID, p.GithubBindStatus) {
			return fmt.Errorf("github: 项目 %s 已更改，丢弃过期的绑定结果", p.ID)
		}
		if status != nil {
			return q.SetProjectGithubBindStatus(ctx, db.SetProjectGithubBindStatusParams{GithubBindStatus: status, ID: p.ID})
		}
		if err := q.SetProjectGithub(ctx, db.SetProjectGithubParams{GithubRepoID: id, ID: p.ID}); err != nil {
			return err
		}
		if rename != "" {
			return s.followRename(ctx, q, *id, rename)
		}
		return nil
	})
	return err == nil, err
}

// releaseHook 在项目不再绑定 repoID 之后删除没有其他项目绑定的仓库 hook；失败只记日志（同步循环会清理）。
func (s *Service) releaseHook(ctx context.Context, repoID *int64) {
	if repoID == nil {
		return
	}
	if err := s.dropHook(ctx, *repoID); err != nil {
		slog.Warn("github: 删除仓库 hook 失败", "repo_id", *repoID, "err", err)
	}
}

// followRename 把记录了该仓库 id 的项目地址改成新名字（旧地址进 github_prev_urls），并同步 PR 记录与仓库 hook 记录里的仓库名。
func (s *Service) followRename(ctx context.Context, q *db.Queries, repoID int64, fullName string) error {
	next := "https://github.com/" + fullName
	now := s.nowMs()
	prjs, err := q.ListProjectsByGithubRepoAny(ctx, &repoID)
	if err != nil {
		return err
	}
	for _, p := range prjs {
		if cur, ok := githubRepoPath(p.RepoUrl); ok && strings.EqualFold(cur, fullName) {
			continue
		}
		var prev []string
		if err := json.Unmarshal([]byte(p.GithubPrevUrls), &prev); err != nil {
			prev = nil
		}
		if p.RepoUrl != nil && *p.RepoUrl != "" && !slices.Contains(prev, *p.RepoUrl) {
			prev = append(prev, *p.RepoUrl)
		}
		if len(prev) > maxPrevURLs {
			prev = prev[len(prev)-maxPrevURLs:]
		}
		if prev == nil {
			prev = []string{}
		}
		b, err := json.Marshal(prev)
		if err != nil {
			return err
		}
		if err := q.SetProjectRepoURL(ctx, db.SetProjectRepoURLParams{
			RepoUrl: &next, GithubPrevUrls: string(b), UpdatedAt: max(now, p.UpdatedAt+1), ID: p.ID,
		}); err != nil {
			return err
		}
	}
	if err := q.SetGithubHooksRepoName(ctx, db.SetGithubHooksRepoNameParams{FullName: fullName, RepoID: repoID}); err != nil {
		return err
	}
	if err := q.SetGithubPullsRepoName(ctx, db.SetGithubPullsRepoNameParams{RepoFullName: fullName, RepoID: repoID}); err != nil {
		return err
	}
	// watch 的键含 full_name：改名后不跟着改会在新旧名字下各轮询一份
	return q.SetGithubWatchesRepoName(ctx, db.SetGithubWatchesRepoNameParams{FullName: fullName, RepoID: repoID})
}

// BindProjects 按仓库地址重新绑定全部候选项目；单个失败只记日志，限流时结束本轮并返回错误（其余项目同样会失败）。
func (s *Service) BindProjects(ctx context.Context) error {
	prjs, err := s.st.Q.ListGithubCandidateProjects(ctx)
	if err != nil {
		return err
	}
	for _, p := range prjs {
		if err := s.BindProject(ctx, p.ID); err != nil {
			if errKind(err) == kindRateLimited {
				return err
			}
			slog.Warn("github: 绑定项目失败", "project", p.ID, "err", err)
		}
	}
	return nil
}
