package repos

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/github/ghrefs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	surveyTimeout  = 25 * time.Second // 现查一遍全部分支的时限
	moveTimeout    = 15 * time.Second // 删或恢复一个分支的时限
	nudgeEvery     = time.Minute
	cleanupLogMax  = 500
	keptProtected  = "protected" // 名单里不出现，只用来说明为什么没删
	keptNoThread   = "no_thread" // 没有线程记录，请求里也没写明是主人单独勾的；同上
	offlineInARow  = 2           // 连着几个没回应就不再往下试
	workPushed     = "pushed"    // thread_work_states.state（internal/workstate 引用本包，不能反过来引用它的常量）
	workUnpushed   = "unpushed"
	outcomeDone    = string(apigen.RepoCleanupDone)
	outcomeKept    = string(apigen.RepoCleanupKept)
	outcomeOffline = string(apigen.RepoCleanupOffline)
	outcomeLimited = string(apigen.RepoCleanupLimited)
	outcomeDenied  = string(apigen.RepoCleanupDenied)
)

var (
	errNotGitHub      = &Error{Status: http.StatusConflict, Code: "repo_not_github", Message: "仓库不在 GitHub 上"}
	errCleanupRunning = &Error{Status: http.StatusConflict, Code: "cleanup_running", Message: "正在清理，等这次删完"}
	errNoPush         = &Error{Status: http.StatusForbidden, Code: "github_no_push", Message: "连着的 GitHub 账号不能改这个仓库"}
	errOtherRepo      = &Error{Status: http.StatusConflict, Code: "repo_changed", Message: "项目换过仓库，这次的不能重试"}
	errNothingToClean = &Error{Status: http.StatusBadRequest, Code: "invalid_request", Message: "没有要删的分支"}
)

// survey 是现查一遍的结果：哪些能清理，其余为什么留下。
type survey struct {
	base string
	snap *ghrefs.Snapshot
	all  map[string]ghrefs.Branch
	tips map[string]string // 镜像里各分支的头提交
	can  []apigen.ProjectRepoCleanupBranch
	none []apigen.ProjectRepoCleanupBranch // 同样已经合并，但确实没有线程记录：主人单独勾了才删
	kept map[string]keptBranch             // 分支名 → 留下的原因
}

type keptBranch struct {
	reason string
	thread *apigen.ProjectRepoThreadRef
}

// survey 现查 GitHub 并逐个判断。已经合并 = 有一个 PR 合进了基线分支，分支现在仍指着它合并时的头提交：squash 合并在
// 提交图上看不出来，合并后又推过的则不能算。仓库不在 GitHub 时 snap 为 nil。
func (s *Service) survey(ctx context.Context, r repoRead) (survey, error) {
	sv := survey{all: map[string]ghrefs.Branch{}, tips: map[string]string{}, kept: map[string]keptBranch{}}
	var err error
	var baseCommit string
	if sv.base, baseCommit, err = s.resolveRef(ctx, r, ""); err != nil {
		return sv, err
	}
	if s.gh == nil || r.prj.Hosted {
		return sv, nil
	}
	if sv.snap, err = s.gh.BranchSnapshot(ctx, r.prj.ID); err != nil || sv.snap == nil {
		return sv, err
	}
	res, err := s.gitRead(ctx, r.dir, refsOutMax, nil, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/")
	if err != nil {
		return sv, err
	}
	for line := range strings.Lines(string(res.out)) {
		sha, ref, _ := strings.Cut(strings.TrimSpace(line), " ")
		sv.tips[strings.TrimPrefix(ref, "refs/heads/")] = sha
	}
	use, err := s.loadBranchUse(ctx, r.prj, sv.snap.Branches)
	if err != nil {
		if ctx.Err() != nil {
			return sv, err
		}
		slog.Warn("查分支有没有线程在用", "project", r.prj.ID, "err", err)
		use = nil
	}

	var names, tips, loose, looseTips []string
	pulls, merged, untracked := map[string]apigen.ProjectRepoPull{}, map[string]int64{}, map[string]bool{}
	for _, b := range sv.snap.Branches {
		sv.all[b.Name] = b
		keep := func(reason apigen.ProjectRepoKeptBranchesReason) {
			sv.kept[b.Name] = keptBranch{reason: string(reason)}
		}
		if b.Name == sv.base || b.Name == deref(r.prj.BaseBranch) || b.Name == sv.snap.Default || b.Protected {
			sv.kept[b.Name] = keptBranch{reason: keptProtected}
			continue
		}
		var hit *ghrefs.Pull
		wasMerged, elsewhere := false, false
		for i, p := range b.Pulls {
			if p.State != string(apigen.RepoPullMerged) {
				continue
			}
			wasMerged = true
			switch {
			case p.HeadSHA != b.SHA:
			case p.Base == sv.base:
				hit = &b.Pulls[i]
			default:
				elsewhere = true
			}
		}
		switch {
		case b.Open:
			keep(apigen.RepoKeptOpen)
		case b.Target:
			keep(apigen.RepoKeptTarget)
		case hit != nil && sv.tips[b.Name] != b.SHA:
			keep(apigen.RepoKeptSyncing)
		case hit != nil:
			k, free := use.of(b)
			if untracked[b.Name] = k.reason == keptNoThread; !free && !untracked[b.Name] {
				sv.kept[b.Name] = k
				continue
			}
			names, tips = append(names, b.Name), append(tips, b.SHA)
			pulls[b.Name], merged[b.Name] = pullView(*hit), hit.MergedAt
		case elsewhere:
			keep(apigen.RepoKeptElsewhere)
		case wasMerged:
			keep(apigen.RepoKeptAhead)
		case len(b.Pulls) > 0:
			keep(apigen.RepoKeptClosed)
		default:
			keep(apigen.RepoKeptUnmerged)
			if tip := sv.tips[b.Name]; tip != "" {
				loose, looseTips = append(loose, b.Name), append(looseTips, tip)
			}
		}
	}
	if len(loose) > 0 {
		if counts := s.aheadBehind(ctx, r.dir, baseCommit, looseTips); counts != nil {
			for i, name := range loose {
				if _, ok := counts[looseTips[i]]; !ok {
					sv.kept[name] = keptBranch{reason: string(apigen.RepoKeptUnrelated)}
				}
			}
		}
	}

	commits, err := s.branchCommits(ctx, r, names, tips, pulls)
	if err != nil {
		return sv, err
	}
	rows, err := s.st.Reader().ListRestoredBranches(ctx, db.ListRestoredBranchesParams{ProjectID: r.prj.ID, RepoID: sv.snap.RepoID})
	if err != nil {
		return sv, err
	}
	for i, name := range names {
		p := pulls[name]
		b := apigen.ProjectRepoCleanupBranch{Branch: apigen.ProjectRepoBranch{Name: name, Commit: commits[i], Pull: &p}}
		if at := merged[name]; at > 0 {
			b.MergedAt = &at
		}
		b.Restored = slices.Contains(rows, db.ListRestoredBranchesRow{Name: name, Sha: tips[i]})
		if untracked[name] {
			sv.none = append(sv.none, b)
		} else {
			sv.can = append(sv.can, b)
		}
	}
	slices.SortStableFunc(sv.can, func(a, b apigen.ProjectRepoCleanupBranch) int {
		return cmp.Compare(deref(b.MergedAt), deref(a.MergedAt))
	})
	slices.SortStableFunc(sv.none, func(a, b apigen.ProjectRepoCleanupBranch) int {
		return cmp.Compare(b.Branch.Commit.TS, a.Branch.Commit.TS)
	})
	return sv, nil
}

func pullView(p ghrefs.Pull) apigen.ProjectRepoPull {
	return apigen.ProjectRepoPull{Number: p.Number, Title: p.Title, URL: p.URL, State: apigen.ProjectRepoPullState(p.State), Draft: p.Draft}
}

// branchUse 是判断一批分支「有没有线程在用」要的记录。
type branchUse struct {
	byPull    map[int64][]string  // PR 编号 → 关联它的线程
	byName    map[string][]string // 分支名 → 推过它、停在它上面的线程
	byHead    map[string][]string // 提交 → HEAD 停在它上面、或推送过它的线程
	threads   map[string]db.ListThreadTitlesRow
	workstate map[string][]db.ListWorkSamplesRow
	partial   bool // PR 与线程的关联查不了：没找到不等于没有
	cut       bool // 有旧采样没有分支名、提交又没记全：没找到不等于没有，也说不出是哪条线程
}

// sameRepoProjects 列出和 prj 是同一个 GitHub 仓库的全部项目（含它自己）：那边的线程也在用这些分支。还没绑上仓库 id 的
// 按地址认，包括改名前的地址。
func (s *Service) sameRepoProjects(ctx context.Context, prj db.Project) ([]string, error) {
	rows, err := s.st.Reader().ListRepoSiblings(ctx, prj.GithubRepoID)
	if err != nil {
		return nil, err
	}
	var urls []string
	if err := json.Unmarshal([]byte(prj.GithubPrevUrls), &urls); err != nil {
		return nil, err
	}
	keys := map[string]bool{repoKey(deref(prj.RepoUrl)): true}
	for _, u := range urls {
		keys[repoKey(u)] = true
	}
	out := []string{prj.ID}
	for _, r := range rows {
		if r.ID != prj.ID && (r.GithubRepoID != nil || keys[repoKey(deref(r.RepoUrl))]) {
			out = append(out, r.ID)
		}
	}
	return out, nil
}

// loadBranchUse 查和这些分支有关的线程记录。
func (s *Service) loadBranchUse(ctx context.Context, prj db.Project, branches []ghrefs.Branch) (*branchUse, error) {
	q := s.st.Reader()
	u := &branchUse{byPull: map[int64][]string{}, byName: map[string][]string{}, byHead: map[string][]string{},
		threads: map[string]db.ListThreadTitlesRow{}, workstate: map[string][]db.ListWorkSamplesRow{}, partial: prj.GithubRepoID == nil}
	var names, refs, shas []string
	var numbers []int64
	tips := map[string]bool{}
	for _, b := range branches {
		names, refs, shas = append(names, b.Name), append(refs, "refs/heads/"+b.Name), append(shas, b.SHA)
		tips[b.SHA] = true
		for _, p := range b.Pulls {
			numbers = append(numbers, int64(p.Number))
		}
	}
	ids := map[string]bool{}
	if prj.GithubRepoID != nil {
		rows, err := q.ListPullThreads(ctx, db.ListPullThreadsParams{RepoID: *prj.GithubRepoID, Numbers: numbers})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			u.byPull[r.Number], ids[r.ThreadID] = append(u.byPull[r.Number], r.ThreadID), true
		}
		heads, err := q.ListHeadRefThreads(ctx, db.ListHeadRefThreadsParams{RepoID: *prj.GithubRepoID, Names: names})
		if err != nil {
			return nil, err
		}
		for _, r := range heads {
			u.byName[r.HeadRef], ids[r.ThreadID] = append(u.byName[r.HeadRef], r.ThreadID), true
		}
	}
	projects, err := s.sameRepoProjects(ctx, prj)
	if err != nil {
		return nil, err
	}
	pushes, err := q.ListRepoPushThreads(ctx, db.ListRepoPushThreadsParams{Projects: projects, Refs: refs})
	if err != nil {
		return nil, err
	}
	for _, r := range pushes {
		name := strings.TrimPrefix(r.Ref, "refs/heads/")
		u.byName[name], ids[r.ThreadID] = append(u.byName[name], r.ThreadID), true
	}
	at, err := q.ListThreadsAtBranches(ctx, db.ListThreadsAtBranchesParams{Projects: projects, Names: pointers(names)})
	if err != nil {
		return nil, err
	}
	for _, r := range at {
		u.byName[r.Branch], ids[r.ThreadID] = append(u.byName[r.Branch], r.ThreadID), true
	}
	on, err := q.ListThreadsAtHeads(ctx, db.ListThreadsAtHeadsParams{Projects: projects, Shas: pointers(shas)})
	if err != nil {
		return nil, err
	}
	for _, r := range on {
		u.byHead[r.Head], ids[r.ThreadID] = append(u.byHead[r.Head], r.ThreadID), true
	}
	// 迁移 0206 之前的采样没有分支名：从它的提交认，认不全时没找到不等于没有
	unnamed, err := q.ListUnnamedWorkSamples(ctx, projects)
	if err != nil {
		return nil, err
	}
	for _, r := range unnamed {
		var held []string
		if err := json.Unmarshal([]byte(r.Commits), &held); err != nil {
			return nil, err
		}
		u.cut = u.cut || r.CommitsTruncated != 0
		for _, sha := range append(held, deref(r.Boundary)) {
			if tips[sha] {
				u.byHead[sha], ids[r.ThreadID] = append(u.byHead[sha], r.ThreadID), true
			}
		}
	}
	list, err := json.Marshal(names)
	if err != nil {
		return nil, err
	}
	trees, err := q.ListProjectWorktreeBranches(ctx, db.ListProjectWorktreeBranchesParams{Projects: pointers(projects), Names: string(list)})
	if err != nil {
		return nil, err
	}
	for _, r := range trees {
		u.byName[r.Branch], ids[r.ID] = append(u.byName[r.Branch], r.ID), true
	}
	holders, err := q.ListThreadsHoldingCommits(ctx, db.ListThreadsHoldingCommitsParams{Projects: projects, Shas: shas})
	if err != nil {
		return nil, err
	}
	for _, r := range holders {
		u.byHead[r.Sha], ids[r.ThreadID] = append(u.byHead[r.Sha], r.ThreadID), true
	}
	credited, err := q.ListThreadsCreditedWithCommits(ctx, db.ListThreadsCreditedWithCommitsParams{Projects: projects, Shas: shas})
	if err != nil {
		return nil, err
	}
	for _, r := range credited {
		u.byHead[r.Sha], ids[r.ThreadID] = append(u.byHead[r.Sha], r.ThreadID), true
	}
	if len(ids) == 0 {
		return u, nil
	}
	tids := slices.Collect(maps.Keys(ids))
	threads, err := q.ListThreadTitles(ctx, tids)
	if err != nil {
		return nil, err
	}
	for _, t := range threads {
		u.threads[t.ID] = t
	}
	samples, err := q.ListWorkSamples(ctx, db.ListWorkSamplesParams{Ids: tids, Projects: projects})
	if err != nil {
		return nil, err
	}
	for _, r := range samples {
		u.workstate[r.ThreadID] = append(u.workstate[r.ThreadID], r)
	}
	return u, nil
}

func pointers(in []string) []*string {
	out := make([]*string, len(in))
	for i := range in {
		out[i] = &in[i]
	}
	return out
}

// of 判断一个分支有没有线程在用。没归档的线程一律算在用；归档的只在上面还有没推送的提交或没提交的改动时算，不知道
// 推没推完的是 archived：再查也还是这样，要主人去看那条线程。旧采样没记全、
// 又没有别的记录的是 incomplete，同样不用重新查。查全了、确实一条记录也没有的是 keptNoThread。没查全的（u 为 nil
// 是查询出错）一律是 unsure，重新查可能就有结果，所以排在 archived 前面。
func (u *branchUse) of(b ghrefs.Branch) (keptBranch, bool) {
	unsure := keptBranch{reason: string(apigen.RepoKeptUnsure)}
	if u == nil {
		return unsure, false
	}
	ids := slices.Concat(u.byName[b.Name], u.byHead[b.SHA])
	for _, p := range b.Pulls {
		ids = append(ids, u.byPull[int64(p.Number)]...)
	}
	archived := keptBranch{reason: string(apigen.RepoKeptArchived)}
	switch {
	case len(ids) > 0 || u.partial:
	case u.cut:
		return keptBranch{reason: string(apigen.RepoKeptIncomplete)}, false
	default:
		return keptBranch{reason: keptNoThread}, false
	}
	found, free := false, true
	for _, id := range ids {
		t, ok := u.threads[id]
		if !ok {
			continue
		}
		found = true
		ref := &apigen.ProjectRepoThreadRef{ID: t.ID, Title: t.Title}
		used := keptBranch{reason: string(apigen.RepoKeptUsed), thread: ref}
		if t.ArchivedAt == nil {
			return used, false
		}
		states := u.workstate[id]
		if len(states) == 0 {
			archived.thread, free = ref, false
		}
		for _, w := range states {
			switch {
			case w.Branch != nil && *w.Branch != b.Name: // 剩下的东西在别的分支上
			case w.Uncommitted > 0 || w.State == workUnpushed:
				return used, false
			case w.State != workPushed:
				archived.thread, free = ref, false
			}
		}
	}
	if !free && !u.partial {
		return archived, false
	}
	return unsure, found && free
}

// Cleanup 现查能清理的分支。没问到 GitHub 不是错误，Issue 写原因。
func (s *Service) Cleanup(ctx context.Context, projectID string) (apigen.ProjectRepoCleanup, error) {
	ctx, cancel := context.WithTimeout(browsing(ctx), surveyTimeout)
	defer cancel()
	out := apigen.ProjectRepoCleanup{Branches: []apigen.ProjectRepoCleanupBranch{}, NoThread: []apigen.ProjectRepoCleanupBranch{}, Kept: []apigen.ProjectRepoKeptBranches{}, Running: s.isCleaning(projectID)}
	r, err := s.openRead(ctx, projectID)
	if err != nil {
		return out, err
	}
	had, err := s.st.Reader().HasBranchCleanups(ctx, projectID)
	if err != nil {
		return out, err
	}
	out.History = had != 0
	sv, err := s.survey(ctx, r)
	out.Base = sv.base
	if err != nil {
		var re *Error
		if sv.base == "" || errors.As(err, &re) {
			return out, err
		}
		slog.Warn("查能清理的分支", "project", projectID, "err", err)
		out.Supported, out.Issue = true, &apigen.ProjectRepoPullsIssue{Reason: pullsReason(err)}
		return out, nil
	}
	if sv.snap == nil {
		return out, nil
	}
	if err := s.clearRestoreConflicts(ctx, projectID, sv); err != nil {
		return out, err
	}
	out.Supported, out.CanDelete, out.Truncated = true, sv.snap.CanPush, sv.snap.Truncated
	if sv.snap.Login != "" {
		out.Login = &sv.snap.Login
	}
	if sv.can != nil {
		out.Branches = sv.can
	}
	if sv.none != nil {
		out.NoThread = sv.none
	}
	groups := map[string]*apigen.ProjectRepoKeptBranches{}
	for _, reason := range []apigen.ProjectRepoKeptBranchesReason{apigen.RepoKeptUsed, apigen.RepoKeptUnsure, apigen.RepoKeptArchived, apigen.RepoKeptIncomplete, apigen.RepoKeptSyncing, apigen.RepoKeptAhead,
		apigen.RepoKeptOpen, apigen.RepoKeptTarget, apigen.RepoKeptElsewhere, apigen.RepoKeptClosed, apigen.RepoKeptUnmerged, apigen.RepoKeptUnrelated} {
		groups[string(reason)] = &apigen.ProjectRepoKeptBranches{Reason: reason}
		out.Kept = append(out.Kept, apigen.ProjectRepoKeptBranches{Reason: reason})
	}
	stale := false
	for _, b := range sv.snap.Branches {
		k, ok := sv.kept[b.Name]
		if g := groups[k.reason]; ok && g != nil {
			g.Branches = append(g.Branches, apigen.ProjectRepoKeptBranch{Name: b.Name, Thread: k.thread})
			stale = stale || g.Reason == apigen.RepoKeptSyncing
		}
	}
	for i := range out.Kept {
		out.Kept[i] = *groups[string(out.Kept[i].Reason)]
	}
	out.Kept = slices.DeleteFunc(out.Kept, func(k apigen.ProjectRepoKeptBranches) bool { return len(k.Branches) == 0 })
	if stale && s.mayNudge(projectID) {
		s.Kick(projectID)
	}
	return out, nil
}

// clearRestoreConflicts 抹掉「已经有同名的分支」：同名的已经没了，页面重新给出「恢复」。
func (s *Service) clearRestoreConflicts(ctx context.Context, projectID string, sv survey) error {
	rows, err := s.st.Reader().ListRestoreConflicts(ctx, db.ListRestoreConflictsParams{ProjectID: projectID, RepoID: sv.snap.RepoID})
	if err != nil {
		return err
	}
	cleared := false
	for _, row := range rows {
		if _, here := sv.all[row.Name]; here {
			continue
		}
		if sv.snap.Truncated { // 名单不全，单独问一次
			if now, err := s.gh.BranchNow(ctx, projectID, row.Name); err != nil || now.SHA != "" {
				continue
			}
		}
		if err := s.st.Q.ClearRestoreConflict(ctx, row.ID); err != nil {
			return err
		}
		cleared = true
	}
	if cleared {
		s.changed(projectID)
	}
	return nil
}

// mayNudge 限制多久催一次同步：同步完页面会重查名单，一直同步不上时不能来回催。
func (s *Service) mayNudge(projectID string) bool {
	s.cleanMu.Lock()
	defer s.cleanMu.Unlock()
	now := s.cfg.Now()
	if now.Sub(s.nudged[projectID]) < nudgeEvery {
		return false
	}
	s.nudged[projectID] = now
	return true
}

func (s *Service) isCleaning(projectID string) bool {
	s.cleanMu.Lock()
	defer s.cleanMu.Unlock()
	return s.cleaning[projectID]
}

// StartCleanup 重新算一遍名单，把要删的逐行落库，再在后台逐个删。提交号对不上、不再符合的当场记下原因，不会去删。
func (s *Service) StartCleanup(ctx context.Context, projectID string, in apigen.ProjectRepoCleanupInput) (apigen.ProjectRepoCleanupLog, error) {
	var none apigen.ProjectRepoCleanupLog
	r, err := s.openRead(ctx, projectID)
	if err != nil {
		return none, err
	}
	s.cleanMu.Lock()
	if s.cleaning[projectID] {
		s.cleanMu.Unlock()
		return none, errCleanupRunning
	}
	s.cleaning[projectID] = true
	s.cleanMu.Unlock()
	started := false
	release := func() {
		s.cleanMu.Lock()
		delete(s.cleaning, projectID)
		s.cleanMu.Unlock()
	}
	defer func() {
		if !started {
			release()
		}
	}()

	sctx, cancel := context.WithTimeout(ctx, surveyTimeout)
	defer cancel()
	sv, err := s.survey(sctx, r)
	switch {
	case err != nil:
		var re *Error
		if errors.As(err, &re) || sv.base == "" {
			return none, err
		}
		slog.Warn("清理分支前核对", "project", projectID, "err", err)
		return none, &Error{Status: http.StatusBadGateway, Code: "github_unavailable", Message: "连不上 GitHub，这次没有删"}
	case sv.snap == nil:
		return none, errNotGitHub
	case !sv.snap.CanPush:
		return none, errNoPush
	}

	now := s.cfg.Now().UnixMilli()
	run := deref(in.Retry)
	if run != "" {
		if err := s.requeue(ctx, r.prj, run, sv, now); err != nil {
			return none, err
		}
	} else {
		run = uuid.NewString()
		if err := s.enqueue(ctx, r, run, in.Branches, sv, now); err != nil {
			return none, err
		}
	}
	started = s.background(func(ctx context.Context) {
		defer func() {
			release()
			s.Kick(projectID)
			s.changed(projectID)
		}()
		s.runCleanup(ctx, r.prj, run, in.Retry != nil, sv)
	})
	return s.CleanupLog(ctx, projectID)
}

// judge 说明一个分支现在还能不能删：能删时返回空串。noThread 是主人单独勾了它、没有线程记录也删；只放开这一种，别的
// 原因照样拦。
func (sv survey) judge(name, sha string, noThread bool) (outcome, reason string) {
	same := func(b apigen.ProjectRepoCleanupBranch) bool {
		return b.Branch.Name == name && b.Branch.Commit.Sha == sha
	}
	switch {
	case slices.ContainsFunc(sv.can, same):
		return "", ""
	case !slices.ContainsFunc(sv.none, same):
	case noThread:
		return "", ""
	default:
		return outcomeKept, keptNoThread
	}
	b, ok := sv.all[name]
	switch {
	case !ok && sv.snap.Truncated: // 没查到它，不能说已经没了
		return outcomeKept, string(apigen.RepoKeptUnsure)
	case !ok:
		return string(apigen.RepoCleanupGone), ""
	case b.SHA != sha:
		return string(apigen.RepoCleanupMoved), ""
	}
	return outcomeKept, sv.kept[name].reason
}

// enqueue 给要删的分支各写一行；已经不能删的直接带着结果。
func (s *Service) enqueue(ctx context.Context, r repoRead, run string, want []struct {
	Name     string `json:"name"`
	NoThread *bool  `json:"noThread,omitempty"`
	Sha      string `json:"sha"`
}, sv survey, now int64) error {
	if len(want) == 0 {
		return errNothingToClean
	}
	can := map[string]apigen.ProjectRepoBranch{}
	for _, b := range slices.Concat(sv.can, sv.none) {
		can[b.Branch.Name] = b.Branch
	}
	rows := make([]db.InsertBranchCleanupParams, 0, len(want))
	seen := map[string]bool{}
	for _, w := range want {
		if seen[w.Name] {
			continue
		}
		seen[w.Name] = true
		if !objectIDRe.MatchString(w.Sha) {
			return &Error{Status: http.StatusBadRequest, Code: "invalid_request", Message: "提交号无效"}
		}
		outcome, reason := sv.judge(w.Name, w.Sha, deref(w.NoThread))
		b, ok := can[w.Name]
		if !ok || b.Commit.Sha != w.Sha {
			var err error
			if b, err = s.lostBranch(ctx, r, w.Name, w.Sha, sv.all[w.Name]); err != nil {
				return err
			}
		}
		raw, err := json.Marshal(b)
		if err != nil {
			return err
		}
		p := db.InsertBranchCleanupParams{ProjectID: r.prj.ID, RepoID: sv.snap.RepoID, Run: run, Name: w.Name, Sha: w.Sha, Branch: string(raw), NoThread: deref(w.NoThread), Detail: optional(reason), CreatedAt: now}
		if outcome != "" {
			p.Outcome, p.DoneAt = &outcome, &now
		}
		rows = append(rows, p)
	}
	return s.st.Tx(ctx, func(q *db.Queries) error {
		for _, p := range rows {
			if err := q.InsertBranchCleanup(ctx, p); err != nil {
				return err
			}
		}
		return nil
	})
}

// lostBranch 拼出不在名单里的分支（刚被删、又有新提交、不再符合）：提交还在镜像里就照常读，不在就只有名字和提交号。
func (s *Service) lostBranch(ctx context.Context, r repoRead, name, sha string, gh ghrefs.Branch) (apigen.ProjectRepoBranch, error) {
	b := apigen.ProjectRepoBranch{Name: name, Commit: apigen.ProjectRepoCommit{Sha: sha, ShortSha: sha[:7], Subject: name, Parents: []string{}}}
	pulls := map[string]apigen.ProjectRepoPull{}
	if len(gh.Pulls) > 0 {
		p := pullView(gh.Pulls[0])
		pulls[name], b.Pull = p, &p
	}
	if res, err := s.git(ctx, gitRun{dir: r.dir, read: true, limit: 64}, "cat-file", "-t", "--end-of-options", sha); err != nil || res.code != 0 {
		return b, err
	}
	commits, err := s.branchCommits(ctx, r, []string{name}, []string{sha}, pulls)
	if err == nil {
		b.Commit = commits[0]
	}
	return b, err
}

// requeue 把一次清理里没问到 GitHub、被中断的分支重新排上。上次可能删掉了只是没等到回答：现在没了的就算删掉了。
func (s *Service) requeue(ctx context.Context, prj db.Project, run string, sv survey, now int64) error {
	n := 0
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		rows, err := q.ListBranchCleanupRun(ctx, db.ListBranchCleanupRunParams{ProjectID: prj.ID, Run: run})
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.RepoID != sv.snap.RepoID {
				return errOtherRepo
			}
			if !slices.Contains([]string{outcomeOffline, outcomeLimited, string(apigen.RepoCleanupInterrupted)}, deref(row.Outcome)) {
				continue
			}
			n++
			outcome, reason := sv.judge(row.Name, row.Sha, row.NoThread)
			if _, seen := sv.all[row.Name]; !seen && sv.snap.Truncated {
				outcome, reason = "", "" // 名单没查全：轮到时单独看它还在不在
			}
			if outcome == string(apigen.RepoCleanupGone) {
				outcome = outcomeDone
			}
			if err := q.RequeueBranchCleanup(ctx, db.RequeueBranchCleanupParams{ID: row.ID, Outcome: optional(outcome), Detail: optional(reason), DoneAt: now}); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && n == 0 {
		return errNothingToClean
	}
	return err
}

// runCleanup 逐个删，每删一个就落库。限流、没有权限时后面的不再试；连着几个没回应也不再试。服务关闭时停下，没轮到的
// 下次启动记成被中断。retry 时这些分支上次可能已经删掉了。
func (s *Service) runCleanup(ctx context.Context, prj db.Project, run string, retry bool, sv survey) {
	rows, err := s.st.Q.ListBranchCleanupRun(ctx, db.ListBranchCleanupRunParams{ProjectID: prj.ID, Run: run})
	if err != nil {
		slog.Warn("读取要清理的分支", "project", prj.ID, "err", err)
		return
	}
	stop, stopDetail, offline := "", "", 0
	for _, row := range rows {
		if row.Outcome != nil {
			continue
		}
		outcome, detail := stop, stopDetail
		if outcome == "" {
			_, listed := sv.all[row.Name]
			var err error
			if outcome, detail, err = s.cleanOne(ctx, prj, row, retry, listed || !sv.snap.Truncated); err != nil && ctx.Err() != nil {
				return
			}
			switch outcome {
			case outcomeDone, string(apigen.RepoCleanupGone):
				s.dropMirrorBranch(ctx, prj.ID, row.Name, row.Sha)
			case outcomeLimited, outcomeDenied:
				stop, stopDetail = outcome, detail
			}
			if offline++; outcome != outcomeOffline {
				offline = 0
			} else if offline == offlineInARow {
				stop, stopDetail = outcome, detail
			}
		}
		// 分支已经删了，就算正在关闭也要记下来
		if err := s.st.Q.SetBranchCleanupOutcome(context.WithoutCancel(ctx), db.SetBranchCleanupOutcomeParams{ID: row.ID, Outcome: outcome, Detail: optional(detail), DoneAt: s.cfg.Now().UnixMilli()}); err != nil {
			slog.Warn("记录分支清理结果", "project", prj.ID, "branch", row.Name, "outcome", outcome, "err", err)
			return
		}
	}
}

// cleanOne 删一个分支。轮到它时名单可能已经过去好一会儿，所以先单独再查一遍：还指着原来的提交、没有新开的 PR、也没有
// 线程用上它。listed 为 false 是名单没查全、里面没有它（只有重试会走到）：是不是受保护、有没有合并过都没核对，只能确认它是
// 不是已经没了，还在就留下。没删成时 err 是没问到 GitHub 的原因，此时 outcome 也已经归好类。
func (s *Service) cleanOne(ctx context.Context, prj db.Project, row db.BranchCleanup, retry, listed bool) (outcome, detail string, err error) {
	ctx, cancel := context.WithTimeout(ctx, moveTimeout)
	defer cancel()
	failed := func(err error) (string, string, error) {
		outcome, detail := moveOutcome("", "", err)
		return outcome, detail, err
	}
	now, err := s.gh.BranchNow(ctx, prj.ID, row.Name)
	kept := func(reason apigen.ProjectRepoKeptBranchesReason) (string, string, error) {
		return outcomeKept, string(reason), nil
	}
	switch {
	case err != nil:
		return failed(err)
	case now.RepoID != row.RepoID: // 刚换了仓库，说不准原来那个的情况
		return outcomeOffline, "", nil
	case now.SHA == "" && retry:
		return outcomeDone, "", nil
	case now.SHA == "":
		return string(apigen.RepoCleanupGone), "", nil
	case now.SHA != row.Sha:
		return string(apigen.RepoCleanupMoved), "", nil
	case !listed:
		return kept(apigen.RepoKeptUnsure)
	case now.Open:
		return kept(apigen.RepoKeptOpen)
	case now.Target:
		return kept(apigen.RepoKeptTarget)
	}
	var b apigen.ProjectRepoBranch
	if err := json.Unmarshal([]byte(row.Branch), &b); err != nil {
		return failed(err)
	}
	head := ghrefs.Branch{Name: row.Name, SHA: row.Sha}
	if b.Pull != nil {
		head.Pulls = []ghrefs.Pull{{Number: b.Pull.Number}}
	}
	use, err := s.loadBranchUse(ctx, prj, []ghrefs.Branch{head})
	if err != nil {
		if ctx.Err() != nil {
			return failed(err)
		}
		slog.Warn("删之前查有没有线程在用", "project", prj.ID, "branch", row.Name, "err", err)
		use = nil
	}
	if k, free := use.of(head); !free && !(row.NoThread && k.reason == keptNoThread) {
		return outcomeKept, k.reason, nil
	}
	res, msg, err := s.gh.DeleteBranch(ctx, prj.ID, row.RepoID, row.Name, row.Sha)
	if err != nil {
		return failed(err)
	}
	return string(res), msg, nil
}

// moveOutcome 把移动分支的结果或失败归成 outcome。
func moveOutcome(res ghrefs.Result, msg string, err error) (outcome, detail string) {
	if err == nil {
		return string(res), msg
	}
	switch pullsReason(err) {
	case apigen.RepoPullsRateLimited:
		return outcomeLimited, ""
	case apigen.RepoPullsNotConnected:
		return outcomeDenied, err.Error()
	}
	return outcomeOffline, err.Error()
}

// dropMirrorBranch 让页面马上看不到删掉的分支，不等下一次拉取。镜像正在拉取时可能抢不到锁，那就由拉取来删。
func (s *Service) dropMirrorBranch(ctx context.Context, projectID, name, sha string) {
	if err := s.gitOK(ctx, s.dir(projectID), "update-ref", "-d", "refs/heads/"+name, sha); err != nil {
		slog.Debug("从镜像里去掉删掉的分支", "project", projectID, "branch", name, "err", err)
	}
}

func optional(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

// CleanupLog 列出最近清理过的分支与进行中的进度。
func (s *Service) CleanupLog(ctx context.Context, projectID string) (apigen.ProjectRepoCleanupLog, error) {
	out := apigen.ProjectRepoCleanupLog{Items: []apigen.ProjectRepoCleanupItem{}, Running: s.isCleaning(projectID)}
	if _, err := s.project(ctx, projectID); err != nil {
		return out, err
	}
	// 先看还在不在跑，再读行：反过来会把最后一刻的进度当成最终结果
	rows, err := s.st.Reader().ListBranchCleanups(ctx, db.ListBranchCleanupsParams{ProjectID: projectID, Lim: cleanupLogMax})
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		item, err := cleanupItem(db.BranchCleanup(row))
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

func cleanupItem(row db.BranchCleanup) (apigen.ProjectRepoCleanupItem, error) {
	it := apigen.ProjectRepoCleanupItem{ID: row.ID, Run: row.Run, At: cmp.Or(deref(row.DoneAt), row.CreatedAt)}
	if err := json.Unmarshal([]byte(row.Branch), &it.Branch); err != nil {
		return it, err
	}
	if row.Outcome != nil {
		o := apigen.ProjectRepoCleanupItemOutcome(*row.Outcome)
		it.Outcome = &o
		if o == apigen.RepoCleanupKept {
			it.KeptReason = row.Detail
		} else {
			it.Detail = row.Detail
		}
	}
	switch {
	case row.Restored == nil:
	case *row.Restored == outcomeDone:
		it.Restored = new(true)
	default:
		why := apigen.ProjectRepoCleanupItemRestoreIssue(*row.Restored)
		it.RestoreIssue, it.RestoreDetail = &why, row.RestoreDetail
	}
	return it, nil
}

// RestoreBranch 用记下的提交号把删掉的分支重建回来。页面关掉也做完并记下结果。
func (s *Service) RestoreBranch(ctx context.Context, projectID string, id int64) (apigen.ProjectRepoCleanupItem, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), moveTimeout)
	defer cancel()
	var none apigen.ProjectRepoCleanupItem
	key := db.GetBranchCleanupParams{ID: id, ProjectID: projectID}
	row, err := s.st.Q.GetBranchCleanup(ctx, key)
	if errors.Is(err, sql.ErrNoRows) || err == nil && deref(row.Outcome) != outcomeDone {
		return none, &Error{Status: http.StatusNotFound, Code: "not_found", Message: "没有这个删掉的分支"}
	}
	if err != nil {
		return none, err
	}
	if s.gh == nil {
		return none, errNotGitHub
	}
	if deref(row.Restored) == outcomeDone {
		return cleanupItem(row)
	}
	var res ghrefs.Result
	var msg string
	now, err := s.gh.BranchNow(ctx, projectID, row.Name)
	other := err == nil && now.RepoID != row.RepoID
	if err == nil && !other {
		res, msg, err = s.gh.RestoreBranch(ctx, projectID, row.RepoID, row.Name, row.Sha)
	}
	outcome, detail := moveOutcome(res, msg, err)
	switch {
	case other:
		outcome = string(apigen.RepoRestoreOtherRepo)
	case outcome == string(ghrefs.Moved):
		outcome = string(apigen.RepoRestoreExists)
	}
	if err := s.st.Q.SetBranchCleanupRestored(context.WithoutCancel(ctx), db.SetBranchCleanupRestoredParams{ID: id, Restored: outcome, RestoreDetail: optional(detail)}); err != nil {
		return none, err
	}
	if outcome == outcomeDone {
		// 提交多半还在镜像里，页面马上就能看到；不在时由拉取带回来
		if err := s.gitOK(ctx, s.dir(projectID), "update-ref", "refs/heads/"+row.Name, row.Sha, zeroOID); err != nil {
			slog.Debug("在镜像里恢复分支", "project", projectID, "branch", row.Name, "err", err)
		}
		s.Kick(projectID)
		s.changed(projectID)
	}
	if row, err = s.st.Q.GetBranchCleanup(context.WithoutCancel(ctx), key); err != nil {
		return none, err
	}
	return cleanupItem(row)
}
