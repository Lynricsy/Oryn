package orbs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// LinkedMount 是要挂到一台 orb 上的一个关联仓库（M53）：关联项目与它在 ~/workspace/linked/ 下的目录名。
type LinkedMount struct {
	ProjectID string
	MountName string
}

// MaxLinkedMounts 是一台 orb 最多挂载的关联仓库数（M53）。
const MaxLinkedMounts = 8

// EventLinkedRepos 表示 orb 的关联仓库挂载清单或挂载状态变化（非状态事件，只需推送 orb 上的线程）。
const EventLinkedRepos = "linked_repos"

// 关联仓库置为 failed 时的原因。
const (
	// linkedTooOld：orbd 的 hello 没有 linked-repos（镜像太旧）。
	linkedTooOld = "orb_too_old"
	// linkedUnavailable：关联项目已归档或没有仓库，setup 参数里没有下发它。
	linkedUnavailable = "project_unavailable"
)

var (
	// ErrMountLimit 表示这次挂载会让 orb 的关联仓库超过 MaxLinkedMounts（API 409 mount_limit）。
	ErrMountLimit = errors.New("orbs: linked repository mount limit reached")
	// ErrMountNameTaken 表示 orb 上已有另一个项目用了这个挂载名。
	ErrMountNameTaken = errors.New("orbs: mount name already used on this orb")
)

// MountLinked 把关联仓库挂到 orb 上：逐条写入 orb_repos（pending；该项目已挂载的跳过）。挂载总数超过 MaxLinkedMounts
// 返回 ErrMountLimit，挂载名已被 orb 上另一个项目占用返回 ErrMountNameTaken，两者都不写入任何一条。有新增时作废这台
// orb 的出站策略缓存（新仓库要放行）、发布 EventLinkedRepos，并在后台 SyncLinked（orb 还没 ready 时由 runPhase 带上）。
func (s *Service) MountLinked(ctx context.Context, orbID string, mounts []LinkedMount) error {
	if len(mounts) == 0 {
		return nil
	}
	added := false
	now := s.now().UnixMilli()
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		rows, err := q.ListOrbRepos(ctx, orbID)
		if err != nil {
			return err
		}
		byProject := make(map[string]string, len(rows)+len(mounts))
		byMount := make(map[string]string, len(rows)+len(mounts))
		for _, r := range rows {
			byProject[r.ProjectID], byMount[r.MountName] = r.MountName, r.ProjectID
		}
		for _, m := range mounts {
			if _, ok := byProject[m.ProjectID]; ok {
				continue
			}
			if _, ok := byMount[m.MountName]; ok {
				return fmt.Errorf("%w: %s", ErrMountNameTaken, m.MountName)
			}
			if len(byProject) >= MaxLinkedMounts {
				return ErrMountLimit
			}
			n, err := q.InsertOrbRepo(ctx, db.InsertOrbRepoParams{OrbID: orbID, ProjectID: m.ProjectID, MountName: m.MountName, CreatedAt: now})
			if err != nil {
				return fmt.Errorf("写入挂载 %s：%w", m.MountName, err)
			}
			byProject[m.ProjectID], byMount[m.MountName] = m.MountName, m.ProjectID
			added = added || n > 0
		}
		return nil
	})
	if err != nil || !added {
		return err
	}
	s.mu.Lock()
	s.policyGen++
	delete(s.policies, orbID)
	s.mu.Unlock()
	s.emitLinked(ctx, orbID)
	go func() {
		if err := s.syncLinked(context.WithoutCancel(ctx), orbID, true); err != nil {
			slog.Warn("同步关联仓库失败", "orb", orbID, "err", err)
		}
	}()
	return nil
}

// CopyLinked 把来源 orb 的挂载清单复制给接替它的 orb（分叉、热换、恢复）：新行一律 pending，不触发同步——新 orb 的
// runPhase 会带上。
func (s *Service) CopyLinked(ctx context.Context, fromOrb, toOrb string) error {
	return s.st.Q.CopyOrbRepos(ctx, db.CopyOrbReposParams{ToOrb: toOrb, FromOrb: fromOrb, Now: s.now().UnixMilli()})
}

// SyncLinked 让 ready 的 orb 按当前挂载清单克隆关联仓库（ctl linked.apply）并回写各挂载的状态；同一台 orb 串行。
// orb 不是 ready 或没有活的 link 时什么也不做（留给下一次 runPhase）；orbd 不支持时把 pending 的挂载置为 failed。
func (s *Service) SyncLinked(ctx context.Context, orbID string) error {
	return s.syncLinked(ctx, orbID, false)
}

// syncLinked 同 SyncLinked；skipReady 为真时，轮到它时挂载已经全部就绪（runPhase 先带上了）就不再重做一次。
func (s *Service) syncLinked(ctx context.Context, orbID string, skipReady bool) error {
	unlock := s.lockLinked(orbID)
	defer unlock()
	if skipReady {
		rows, err := s.st.Q.ListOrbRepos(ctx, orbID)
		if err == nil && !slices.ContainsFunc(rows, func(r db.ListOrbReposRow) bool { return r.State != string(apigen.LinkedRepoReady) }) {
			return nil
		}
	}
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		return err
	}
	s.mu.Lock()
	l := s.links[orbID]
	s.mu.Unlock()
	if orb.State != StateReady || l == nil || l.runner || l.sandbox || l.ctl.Err() != nil {
		return nil
	}
	return s.linkedApply(ctx, l, orb)
}

// lockLinked 取 orb 的关联仓库同步锁，返回解锁函数。
func (s *Service) lockLinked(orbID string) func() {
	v, _ := s.linkedSync.LoadOrStore(orbID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// pendingLinked 报告 orb 上有没有还在等克隆的挂载；读库失败按没有处理（下一次 runPhase 或 SyncLinked 再看）。
func (s *Service) pendingLinked(ctx context.Context, orbID string) bool {
	n, err := s.st.Q.CountPendingOrbRepos(ctx, orbID)
	if err != nil {
		slog.Warn("读取 orb 待克隆的挂载失败", "orb", orbID, "err", err)
	}
	return n > 0
}

// linkedApply 按当前配置生成参数、更新出站策略，经 l 调 linked.apply 并回写结果。调用方持有 orb 的同步锁。
func (s *Service) linkedApply(ctx context.Context, l *orbLink, orb db.Orb) error {
	if !slices.Contains(l.hello.Features, FeatureLinkedRepos) {
		s.failPendingLinked(ctx, orb.ID, linkedTooOld)
		return nil
	}
	if s.setup == nil {
		return nil
	}
	gen := s.policyGeneration()
	planAt := s.now().UnixMilli()
	plan, err := s.setup.Plan(ctx, orb)
	if err != nil {
		return fmt.Errorf("生成 setup 参数：%w", err)
	}
	s.setPolicy(orb.ID, plan.Egress, gen)
	cctx, cancel := context.WithTimeout(ctx, s.cfg.SetupTimeout)
	defer cancel()
	var res apigen.LinkCtlLinkedApplyResult
	if err := l.ctl.Call(cctx, string(apigen.MethodLinkedApply), plan.Params, &res); err != nil {
		return fmt.Errorf("linked.apply：%w", err)
	}
	s.applyLinkedResults(ctx, orb.ID, planAt, plan.Params.LinkedRepos, res.LinkedRepos)
	return nil
}

// applyLinkedResults 回写一次关联仓库步骤的结果：ok → ready（lfsError 非空时记进 error，状态仍是 ready），否则 failed。
// sent 是这次下发的清单，planAt 是生成它之前的时间：在那之前写入、仍是 pending 却不在清单里的挂载（关联项目已归档或
// 没有仓库）置为 failed；之后才写入的留给下一次同步。有变化时发布事件。
func (s *Service) applyLinkedResults(ctx context.Context, orbID string, planAt int64, sent []apigen.LinkCtlLinkedRepo, rs []apigen.LinkCtlLinkedRepoResult) {
	rows, err := s.st.Q.ListOrbRepos(ctx, orbID)
	if err != nil {
		slog.Warn("读取 orb 挂载失败，关联仓库状态没有回写", "orb", orbID, "err", err)
		return
	}
	want := make(map[string]db.SetOrbRepoStateParams, len(rs))
	for _, r := range rs {
		st := db.SetOrbRepoStateParams{OrbID: orbID, MountName: r.Mount, State: string(apigen.LinkedRepoFailed), Error: r.Error}
		if r.Ok {
			st.State, st.Error = string(apigen.LinkedRepoReady), nonEmpty(r.LfsError)
		}
		want[r.Mount] = st
	}
	for _, row := range rows {
		if _, ok := want[row.MountName]; ok || row.State != string(apigen.LinkedRepoPending) || row.CreatedAt >= planAt ||
			slices.ContainsFunc(sent, func(l apigen.LinkCtlLinkedRepo) bool { return l.Mount == row.MountName }) {
			continue
		}
		want[row.MountName] = db.SetOrbRepoStateParams{OrbID: orbID, MountName: row.MountName, State: string(apigen.LinkedRepoFailed), Error: new(linkedUnavailable)}
	}
	s.setLinkedStates(ctx, orbID, rows, want)
}

// failPendingLinked 把 orb 上 pending 的挂载置为 failed（原因 reason）；有变化时发布事件。
func (s *Service) failPendingLinked(ctx context.Context, orbID, reason string) {
	rows, err := s.st.Q.ListOrbRepos(ctx, orbID)
	if err != nil {
		slog.Warn("读取 orb 挂载失败", "orb", orbID, "err", err)
		return
	}
	want := map[string]db.SetOrbRepoStateParams{}
	for _, row := range rows {
		if row.State == string(apigen.LinkedRepoPending) {
			want[row.MountName] = db.SetOrbRepoStateParams{OrbID: orbID, MountName: row.MountName, State: string(apigen.LinkedRepoFailed), Error: new(reason)}
		}
	}
	s.setLinkedStates(ctx, orbID, rows, want)
}

// setLinkedStates 写入与现有行不同的状态；有写入时发布 EventLinkedRepos。
func (s *Service) setLinkedStates(ctx context.Context, orbID string, rows []db.ListOrbReposRow, want map[string]db.SetOrbRepoStateParams) {
	changed := false
	for _, row := range rows {
		st, ok := want[row.MountName]
		if !ok || (st.State == row.State && derefStr(st.Error) == derefStr(row.Error)) {
			continue
		}
		if err := s.st.Q.SetOrbRepoState(ctx, st); err != nil {
			slog.Warn("回写关联仓库状态失败", "orb", orbID, "mount", row.MountName, "err", err)
			continue
		}
		changed = true
	}
	if changed {
		s.emitLinked(ctx, orbID)
	}
}

// emitLinked 发布 EventLinkedRepos。
func (s *Service) emitLinked(ctx context.Context, orbID string) {
	orb, err := s.Get(ctx, orbID)
	if err != nil {
		slog.Warn("读取 orb 失败，关联仓库事件没有发布", "orb", orbID, "err", err)
		return
	}
	s.emitInfo(ctx, EventLinkedRepos, orb)
}

// linkedPlan 是 planLinked 给 plan() 的其余部分：要放行与写 insteadOf 的 https 仓库、托管仓库的 GitHosts 条目，以及
// 需要并入令牌主机的关联项目。
type linkedPlan struct {
	repos         []gitRepo
	hostedEntries []string
	projects      []string
	// gates 是已挂载的 GitHub 仓库（小写 owner/repo）各自项目的门禁（egress.GitHubAccess.RepoGates）；没有时为 nil。
	gates map[string]*egress.GateConfig
}

// planLinked 把 orb 挂载的关联仓库（M53）写进 plan：每个可用的挂载一条 LinkCtlLinkedRepo（不论挂载状态，orbd 已有
// 检出时跳过克隆），托管项目追加托管路由。关联项目已归档、或既没有仓库地址又不是托管项目（或没有 public_url）时跳过：
// 不下发、不放行。说明取主项目 projectID 里这条关联的 note（关联已删时为空）。
// seeds 非 nil 时（还没有线程的池 orb，见 seedsFor）把其中没有挂载的逐条写进 LinkedSeeds，同样放行。
func (d *DefaultSetup) planLinked(ctx context.Context, projectID, orbID string, seeds []db.ListProjectLinkSeedsRow, plan *SetupPlan) (linkedPlan, error) {
	var out linkedPlan
	rows, err := d.Store.Q.ListOrbRepos(ctx, orbID)
	if err != nil {
		return out, fmt.Errorf("读取关联仓库: %w", err)
	}
	mounted := make(map[string]bool, len(rows))
	if len(rows) > 0 {
		links, err := d.Store.Q.ListProjectLinks(ctx, projectID)
		if err != nil {
			return out, fmt.Errorf("读取项目关联: %w", err)
		}
		notes := make(map[string]string, len(links))
		for _, l := range links {
			notes[l.LinkedProjectID] = l.Note
		}
		for _, r := range rows {
			mounted[r.ProjectID] = true
			if r.ArchivedAt != nil {
				continue
			}
			if _, msg := RepoPause(r.GithubRepoID, r.GithubBindStatus); msg != "" {
				return out, fmt.Errorf("%s：%s", r.Name, msg)
			}
			src := linkedSource{
				projectID: r.ProjectID, mount: r.MountName, note: notes[r.ProjectID], name: r.Name, repoURL: r.RepoUrl,
				baseBranch: r.BaseBranch, gates: r.GithubGates, hosted: r.Hosted, shallow: r.ShallowClone, prevURLs: r.GithubPrevUrls,
			}
			if lr, ok := d.linkedItem(src, plan, &out); ok {
				plan.Params.LinkedRepos = append(plan.Params.LinkedRepos, lr)
			}
		}
	}
	for _, r := range seeds {
		if mounted[r.ProjectID] {
			continue
		}
		if _, msg := RepoPause(r.GithubRepoID, r.GithubBindStatus); msg != "" {
			return out, fmt.Errorf("%s：%s", r.Name, msg)
		}
		src := linkedSource{
			projectID: r.ProjectID, mount: r.MountName, note: r.Note, name: r.Name, repoURL: r.RepoUrl,
			baseBranch: r.BaseBranch, gates: r.GithubGates, hosted: r.Hosted, shallow: r.ShallowClone, prevURLs: r.GithubPrevUrls,
		}
		if lr, ok := d.linkedItem(src, plan, &out); ok {
			plan.Params.LinkedSeeds = append(plan.Params.LinkedSeeds, lr)
		}
	}
	return out, nil
}

// linkedSource 是要下发的一个关联仓库（挂载行或种子）与关联项目的克隆字段。
type linkedSource struct {
	projectID, mount, note, name string
	repoURL, baseBranch, gates   *string
	hosted, shallow              bool
	prevURLs                     string
}

// linkedItem 生成 src 的 LinkCtlLinkedRepo，并把它要放行的仓库、托管路由、门禁与令牌项目记进 out / plan；
// 托管项目没有 public_url、或既不是托管项目又没有仓库地址时返回 false（不下发、不放行）。
func (d *DefaultSetup) linkedItem(src linkedSource, plan *SetupPlan, out *linkedPlan) (apigen.LinkCtlLinkedRepo, bool) {
	lr := apigen.LinkCtlLinkedRepo{
		Mount: src.mount, Shallow: src.shallow, ProjectID: src.projectID, Name: src.name,
		BaseBranch: nonEmpty(src.baseBranch), Note: nonEmpty(new(src.note)),
	}
	switch {
	case src.hosted:
		if d.PublicURL == "" {
			return lr, false
		}
		// 同主仓库：不设 Branch（服务端 HEAD 指向基线），地址用与 GitHosts 条目相同的小写主机
		clone := HostedCloneURL(d.PublicURL, src.projectID)
		lr.URL = clone
		if entry, route, ok := hostedGitEntry(clone, src.projectID); ok {
			scheme, _, _ := strings.Cut(clone, "://")
			lr.URL = strings.ToLower(scheme) + "://" + entry
			out.hostedEntries = append(out.hostedEntries, entry)
			plan.Egress.HostedGit = append(plan.Egress.HostedGit, route)
		} else {
			slog.Warn("托管关联仓库的克隆地址不能写进 orb 的 git 配置", "project", src.projectID, "url", clone)
		}
	case src.repoURL != nil && *src.repoURL != "":
		lr.URL, lr.Branch, lr.Repo = *src.repoURL, nonEmpty(src.baseBranch), new(RepoLabel(src.repoURL, false))
		if prev := prevURLs(src.prevURLs); len(prev) > 0 {
			lr.PreviousUrls = prev
		}
		if host, path, ok := HTTPSRepo(*src.repoURL); ok {
			out.repos = append(out.repos, gitRepo{host: host, path: path})
		}
		if name, ok := GitHubRepoName(src.repoURL); ok {
			if out.gates == nil {
				out.gates = map[string]*egress.GateConfig{}
			}
			out.gates[name] = gateConfig(ParseGitHubGates(src.gates))
		}
		out.projects = append(out.projects, src.projectID)
	default:
		return lr, false
	}
	return lr, true
}

// availableSeeds 留下种子里可用的关联（未归档，且是托管项目或有仓库地址），至多 MaxLinkedMounts 个。
// 项目快照的配置哈希与 setup 计划共用这份结果。
func availableSeeds(rows []db.ListProjectLinkSeedsRow) []db.ListProjectLinkSeedsRow {
	out := rows[:0:0]
	for _, r := range rows {
		if r.ArchivedAt == nil && (r.Hosted || (r.RepoUrl != nil && *r.RepoUrl != "")) && len(out) < MaxLinkedMounts {
			out = append(out, r)
		}
	}
	return out
}

// seedsFor 报告 orb 这次的 setup 参数是否带种子：可信、还没有线程的池 orb（warming / idle / prebuild）。
// 种子随它们进入项目快照与预热池；线程的 orb（含刚认领的 claimed）只按挂载清单处理，没挂载的种子由 orbd 删除。
func seedsFor(orb db.Orb) bool {
	if orb.Untrusted {
		return false
	}
	switch derefStr(orb.PoolState) {
	case PoolWarming, PoolIdle, PoolPrebuild:
		return true
	}
	return false
}

// RepoLabel 是仓库给提示词与界面的展示值：GitHub 仓库写 owner/repo，其它写仓库地址；托管仓库或没有仓库时为空。
func RepoLabel(repoURL *string, hosted bool) string {
	if hosted || repoURL == nil || *repoURL == "" {
		return ""
	}
	if host, path, ok := HTTPSRepo(*repoURL); ok && host == "github.com" {
		return path
	}
	return *repoURL
}
