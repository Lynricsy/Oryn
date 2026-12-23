package threads

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
)

// 中途挂载关联仓库（M53）的错误码。
const (
	// CodeMountLimit：线程的 orb 已挂满 orbs.MaxLinkedMounts 个关联仓库。
	CodeMountLimit = "mount_limit"
	// CodeMountNameTaken：orb 上已有另一个项目用了这个挂载名（不同项目的关联给了同一个挂载名）。
	CodeMountNameTaken = "mount_name_conflict"
)

// LinkedMountRequest 选线程中途要挂载的关联仓库：ProjectID（主人在信息面板选，REST）与 MountName（orb 内
// `oryn repo add <名字>`）恰好一个非空，都指线程主项目里的一条关联。
type LinkedMountRequest struct {
	ProjectID string
	MountName string
	// Wait > 0 时同步等这次挂载的克隆结束（至多这么久），再读回挂载状态；0 = 写入后立即返回（克隆在后台进行）。
	Wait time.Duration
}

// MountLinkedRepo 给线程的 orb 中途挂载一个关联仓库（M53）：写入 orb_repos（pending）并在后台克隆。返回该挂载的当前状态，
// added 为假表示这个项目已经挂载（原样返回现有的那一行）。线程须是未归档的工作线程、属于某个项目、在自己的 orb 上
// （不是 Runner、box、协调宿主、助手的电脑或沙箱）且可信；orb 已回收 → workspace_saved。全自动线程能否调用由调用方把关。
func (s *Service) MountLinkedRepo(ctx context.Context, threadID string, req LinkedMountRequest) (repo apigen.LinkedRepo, added bool, err error) {
	t, err := s.st.Q.GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return apigen.LinkedRepo{}, false, errf("not_found", "thread not found")
	}
	if err != nil {
		return apigen.LinkedRepo{}, false, err
	}
	switch {
	case t.Kind != KindWork:
		return apigen.LinkedRepo{}, false, errf("invalid", "only work threads can mount linked repositories")
	case t.ArchivedAt != nil:
		return apigen.LinkedRepo{}, false, errf("archived", "thread is archived")
	case t.ProjectID == nil:
		return apigen.LinkedRepo{}, false, errf("invalid", "thread has no project")
	case t.Untrusted:
		return apigen.LinkedRepo{}, false, errf("invalid", "untrusted threads cannot mount linked repositories")
	case t.Cwd != nil:
		return apigen.LinkedRepo{}, false, errf("invalid", "linked repositories need the thread's own orb")
	case t.OrbID == nil || *t.OrbID == "":
		if t.WorkspaceArchiveID != nil {
			return apigen.LinkedRepo{}, false, errf(CodeWorkspaceSaved, "the thread's workspace was saved and its orb released; send the thread a message to restore it first")
		}
		return apigen.LinkedRepo{}, false, errf("invalid", "thread has no orb")
	case s.links == nil:
		return apigen.LinkedRepo{}, false, errf("invalid", "linked repositories are not supported")
	}
	orbID := *t.OrbID
	o, err := s.st.Q.GetOrb(ctx, orbID)
	if errors.Is(err, sql.ErrNoRows) {
		return apigen.LinkedRepo{}, false, errf("invalid", "thread has no orb")
	}
	if err != nil {
		return apigen.LinkedRepo{}, false, err
	}
	if orbs.IsRunner(o) || o.Box != 0 || o.Coordinator || o.Computer != 0 || orbs.IsSandbox(o) {
		return apigen.LinkedRepo{}, false, errf("invalid", "linked repositories need the thread's own orb")
	}
	if o.Untrusted {
		return apigen.LinkedRepo{}, false, errf("invalid", "untrusted threads cannot mount linked repositories")
	}
	var mounts []orbs.LinkedMount
	if req.MountName != "" {
		mounts, err = s.links.ResolveNames(ctx, *t.ProjectID, &[]string{req.MountName})
	} else {
		mounts, err = s.links.Resolve(ctx, *t.ProjectID, &[]string{req.ProjectID})
	}
	if err != nil {
		return apigen.LinkedRepo{}, false, asThreadErr(err)
	}
	m := mounts[0]
	if r, ok, err := s.orbRepo(ctx, orbID, m.ProjectID); err != nil || ok {
		return r, false, err
	}
	// 挂载清单随更换环境复制到新 orb：复制之后才写进旧 orb 的那一行会丢，所以同样经写入口
	cur, done, err := s.orbs.BeginThreadWrite(ctx, orbID, threadID)
	if errors.Is(err, orbs.ErrSwapping) {
		return apigen.LinkedRepo{}, false, errf(CodeOrbSwapping, "this orb is being swapped; mount the repository again once the swap finishes")
	}
	if err != nil {
		return apigen.LinkedRepo{}, false, err
	}
	orbID = *cur.OrbID
	err = s.orbs.MountLinked(ctx, orbID, mounts)
	done()
	switch {
	case errors.Is(err, orbs.ErrMountLimit):
		return apigen.LinkedRepo{}, false, errf(CodeMountLimit, "this orb already mounts 8 linked repositories")
	case errors.Is(err, orbs.ErrMountNameTaken):
		return apigen.LinkedRepo{}, false, errf(CodeMountNameTaken, "another project is already mounted as "+m.MountName+" on this orb")
	case err != nil:
		return apigen.LinkedRepo{}, false, err
	}
	if req.Wait > 0 {
		wctx, cancel := context.WithTimeout(ctx, req.Wait)
		err := s.orbs.SyncLinked(wctx, orbID)
		cancel()
		if err != nil && ctx.Err() != nil {
			return apigen.LinkedRepo{}, false, ctx.Err()
		}
		// 同步失败（超时、link 断开）不算挂载失败：挂载行已写入，读回的状态仍是 pending，留给下一次同步
	}
	r, ok, err := s.orbRepo(ctx, orbID, m.ProjectID)
	if err == nil && !ok {
		err = errors.New("threads: mounted linked repository is missing")
	}
	return r, true, err
}

// orbRepo 读 orb 上 projectID 的挂载（ok 为假 = 没有挂载）。
func (s *Service) orbRepo(ctx context.Context, orbID, projectID string) (apigen.LinkedRepo, bool, error) {
	rows, err := s.st.Q.ListThreadOrbRepos(ctx, orbID)
	if err != nil {
		return apigen.LinkedRepo{}, false, err
	}
	for i, r := range rows {
		if r.ProjectID == projectID {
			return linkedReposAPI("", rows[i:i+1], nil)[0], true, nil
		}
	}
	return apigen.LinkedRepo{}, false, nil
}
