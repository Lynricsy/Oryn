package coord

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/links"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// repoAddWait 是 repo.add 同步等克隆的上限；超时返回 state = pending，克隆继续在后台进行。
const repoAddWait = 5 * time.Minute

// linkedPath 是关联仓库在 orb 里的目录（给 agent 的字面形式）。
func linkedPath(name string) string { return "~/workspace/linked/" + name }

// repoCaller 是 repo.* 共用的前置检查：调用方线程属于本 orb 且属于某个项目。
func (s *Service) repoCaller(ctx context.Context, orbID, threadID string) (db.Thread, error) {
	c, err := s.caller(ctx, orbID, threadID)
	if err != nil {
		return db.Thread{}, err
	}
	if c.ProjectID == nil {
		return db.Thread{}, ctlErr(CodeInvalid, "this thread has no project")
	}
	return c, nil
}

// onRepoList 列出调用方 orb 已挂载的关联仓库，以及调用方线程所属项目里可用但还没挂的关联（M53，`oryn repo ls`）。
// 只读：不限速、不审计。
func (s *Service) onRepoList(ctx context.Context, orbID string, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlRepoListParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	c, err := s.repoCaller(ctx, orbID, p.ThreadID)
	if err != nil {
		return nil, err
	}
	rows, err := s.st.Q.ListOrbRepos(ctx, orbID)
	if err != nil {
		return nil, err
	}
	res := apigen.LinkCtlRepoListResult{Mounted: make([]apigen.LinkCtlRepoMounted, 0, len(rows)), Available: []apigen.LinkCtlRepoAvailable{}}
	mounted := make(map[string]bool, len(rows))
	for _, r := range rows {
		mounted[r.ProjectID] = true
		res.Mounted = append(res.Mounted, apigen.LinkCtlRepoMounted{Name: r.MountName, Path: linkedPath(r.MountName), Project: r.Name,
			Repo: repoLabel(r.RepoUrl, r.Hosted), State: apigen.LinkCtlRepoMountedState(r.State), Error: r.Error})
	}
	ls, err := s.st.Q.ListProjectLinks(ctx, *c.ProjectID)
	if err != nil {
		return nil, err
	}
	for _, l := range ls {
		if mounted[l.LinkedProjectID] || !links.Available(l.ArchivedAt, l.RepoUrl, l.Hosted) {
			continue
		}
		res.Available = append(res.Available, apigen.LinkCtlRepoAvailable{Name: l.MountName, Project: l.Name,
			Repo: repoLabel(l.RepoUrl, l.Hosted), Note: l.Note})
	}
	return res, nil
}

// onRepoAdd 把调用方线程所属项目里挂载名为 name 的关联仓库挂到本 orb（M53，`oryn repo add`），同步等克隆结束（至多
// repoAddWait）后读回状态。不可信线程与全自动线程 → forbidden（agent 不经主人确认就能扩大 orb 能读写、能推送的仓库）；
// 不在关联里、对方不可用、orb 已挂满 → invalid_params。每线程每小时 6 次，并记审计。
func (s *Service) onRepoAdd(ctx context.Context, orbID string, params json.RawMessage) (_ any, err error) {
	var p apigen.LinkCtlRepoAddParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	c, err := s.repoCaller(ctx, orbID, p.ThreadID)
	if err != nil {
		return nil, err
	}
	o, err := s.st.Q.GetOrb(ctx, orbID)
	if err != nil {
		return nil, err
	}
	if c.Untrusted || o.Untrusted || o.Automation {
		return nil, ctlErr(CodeForbidden, "linked repositories cannot be added from untrusted or automated threads")
	}
	defer func() {
		s.audit(ctx, string(apigen.ActorKindAgent), c.ID, false, string(apigen.ActionRepoAdd), c.ID, "", p.Name, err)
	}()
	if p.Name == "" {
		return nil, ctlErr("invalid_params", "name is required")
	}
	if !s.lim.allow(c.ID+"|repo_add", s.cfg.Now(), repoAddRules) {
		return nil, ctlErr(CodeRateLimited, "adding linked repositories is limited to 6 per hour per thread")
	}
	repo, _, merr := s.th.MountLinkedRepo(ctx, c.ID, threads.LinkedMountRequest{MountName: p.Name, Wait: repoAddWait})
	if merr != nil {
		return nil, repoCtlErr(merr)
	}
	return apigen.LinkCtlRepoAddResult{Name: repo.MountName, Path: linkedPath(repo.MountName),
		State: apigen.LinkCtlRepoAddResultState(repo.State), Error: repo.Error}, nil
}

// repoCtlErr 把挂载的业务错误转成 ctl 错误：选择不合法、orb 已挂满、挂载名冲突都是 invalid_params。
func repoCtlErr(err error) error {
	var te *threads.Error
	if errors.As(err, &te) {
		switch te.Code {
		case "invalid", threads.CodeMountLimit, threads.CodeMountNameTaken:
			return ctlErr("invalid_params", te.Message)
		}
	}
	return asCtlErr(err)
}

// repoLabel 是仓库的展示值（owner/repo 或仓库地址；托管仓库为 nil）。
func repoLabel(repoURL *string, hosted bool) *string {
	if l := orbs.RepoLabel(repoURL, hosted); l != "" {
		return &l
	}
	return nil
}
