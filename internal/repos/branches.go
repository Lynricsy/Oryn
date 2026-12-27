package repos

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	branchesMax   = 500    // 分支概览至多列出多少个（最近有提交的在前）
	graphMax      = 200000 // 算领先落后时至多读的提交数，超过就不算
	pullsTTL      = time.Minute
	pullsFailTTL  = 2 * time.Minute         // 查询失败后这段时间内用库里存的，不再问 GitHub
	pullsTimeout  = 8 * time.Second         // 问一次 GitHub 的时限
	pullsWait     = 2500 * time.Millisecond // 第一次打开时最多让页面等这么久，之后先回库里的，取到再通知
	pullsCacheMax = 256                     // 缓存的项目数上限，满了整体清空
)

// Branches 列出分支与各自的状态：头提交（带线程与 role）、比基线分支多和少几个提交、最近的 PR 与它的检查。默认分支排第一，
// 其余按头提交时间从新到旧。retry 为真时上次没问到 GitHub 的马上再问一次。
func (s *Service) Branches(ctx context.Context, projectID string, retry bool) (apigen.ProjectRepoBranchList, error) {
	ctx = browsing(ctx)
	out := apigen.ProjectRepoBranchList{Branches: []apigen.ProjectRepoBranch{}}
	r, err := s.openRead(ctx, projectID)
	if err != nil {
		return out, err
	}
	if out.Base, out.BaseCommit, err = s.resolveRef(ctx, r, ""); err != nil {
		return out, err
	}
	res, err := s.gitRead(ctx, r.dir, refsOutMax, nil, "for-each-ref", "--sort=-committerdate",
		"--count="+strconv.Itoa(branchesMax+1), "--format=%(objectname) %(refname)", "refs/heads/")
	if err != nil {
		return out, err
	}
	names, tips := []string{out.Base}, []string{out.BaseCommit}
	for line := range strings.Lines(string(res.out)) {
		sha, ref, _ := strings.Cut(strings.TrimSpace(line), " ")
		if name := strings.TrimPrefix(ref, "refs/heads/"); name != "" && name != out.Base {
			names, tips = append(names, name), append(tips, sha)
		}
	}
	if len(names) > branchesMax {
		names, tips, out.Truncated = names[:branchesMax], tips[:branchesMax], true
	}

	args := append([]string{"log", "--no-walk=unsorted", "--format=" + logFormat, "--end-of-options"}, tips...)
	if res, err = s.gitRead(ctx, r.dir, scanOutMax, nil, append(args, "--")...); err != nil {
		return out, err
	}
	bySha := map[string]apigen.ProjectRepoCommit{}
	for _, c := range parseLog(res.out) {
		bySha[c.Sha] = c
	}
	pulls, source, issue := s.branchPulls(ctx, r.prj, retry)
	out.Pulls, out.PullsIssue = source, issue
	commits := make([]apigen.ProjectRepoCommit, len(names))
	for i, name := range names {
		commits[i] = bySha[tips[i]]
		if p, ok := pulls[name]; ok {
			commits[i].Pull = &p.Number
		}
	}
	s.attribute(ctx, r.prj, commits)
	s.mergeTitles(ctx, r.dir, commits)
	counts := s.aheadBehind(ctx, r.dir, out.BaseCommit, tips)
	for i, name := range names {
		b := apigen.ProjectRepoBranch{Name: name, Commit: commits[i], Default: i == 0}
		if n, ok := counts[tips[i]]; ok {
			b.Ahead, b.Behind = &n[0], &n[1]
		}
		if p, ok := pulls[name]; ok && i > 0 {
			b.Pull = &p
		}
		out.Branches = append(out.Branches, b)
	}
	return out, nil
}

// aheadBehind 算各头提交比 base 多几个、少几个提交。一次读出整张提交图在内存里数：每个分支起一个 git 进程，上百个分支要十几秒；
// `%(ahead-behind)` 要 git 2.41，低于它的部署还很多。和 base 没有共同历史的不算；
// 历史超过 graphMax 时返回 nil。
func (s *Service) aheadBehind(ctx context.Context, dir, base string, tips []string) map[string][2]int {
	res, err := s.gitRead(ctx, dir, scanOutMax, nil, "log", "--format=%H %P", "--max-count="+strconv.Itoa(graphMax+1), "--branches", "--end-of-options", base, "--")
	if err != nil {
		slog.Warn("读取提交图", "dir", dir, "err", err)
		return nil
	}
	at := map[string]int{}
	id := func(sha string) int {
		i, ok := at[sha]
		if !ok {
			i = len(at)
			at[sha] = i
		}
		return i
	}
	var parents [][]int
	n := 0
	for line := range strings.Lines(string(res.out)) {
		f := strings.Fields(line)
		var ps []int
		i := id(f[0])
		for _, p := range f[1:] {
			ps = append(ps, id(p))
		}
		parents = append(parents, make([][]int, len(at)-len(parents))...)
		parents[i] = ps
		n++
	}
	if n > graphMax {
		return nil
	}
	// seen[i] 是最近一次走到 i 的那一趟的编号，免得每趟清零
	seen := make([]int, len(parents))
	walk := func(tip string, pass int, visit func(int)) {
		i, ok := at[tip]
		if !ok {
			return
		}
		stack := []int{i}
		seen[i] = pass
		for len(stack) > 0 {
			i = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			visit(i)
			for _, p := range parents[i] {
				if seen[p] != pass {
					seen[p] = pass
					stack = append(stack, p)
				}
			}
		}
	}
	inBase, baseN := make([]bool, len(parents)), 0
	walk(base, 1, func(i int) { inBase[i] = true; baseN++ })
	out := make(map[string][2]int, len(tips))
	for k, tip := range tips {
		if _, ok := out[tip]; ok {
			continue
		}
		ahead, both := 0, 0
		walk(tip, k+2, func(i int) {
			if inBase[i] {
				both++
			} else {
				ahead++
			}
		})
		if both > 0 {
			out[tip] = [2]int{ahead, baseN - both}
		}
	}
	return out
}

// pullsEntry 是一个项目各分支最近的 PR；failed 时 GitHub 没答上来（有更早查到的就仍带着），pending 时还没等到。
type pullsEntry struct {
	pulls           map[string]apigen.ProjectRepoPull
	at              time.Time // 这次问的时刻
	got             time.Time // pulls 是什么时候查到的
	failed, pending bool
	reason          apigen.ProjectRepoPullsIssueReason
}

// branchPulls 返回各分支最近的 PR（按分支名）与它的来源。有缓存时立即返回，过期的在后台重查，有变化再通知页面；
// GitHub 查不到时用更早查到的，从没查到过时退回 webhook 存在库里的 PR（只有在 Oryn 里见过的）。
func (s *Service) branchPulls(ctx context.Context, prj db.Project, retry bool) (map[string]apigen.ProjectRepoPull, apigen.ProjectRepoPullSource, *apigen.ProjectRepoPullsIssue) {
	if s.gh == nil {
		return nil, apigen.RepoPullNone, nil
	}
	now := s.cfg.Now()
	s.pullsMu.Lock()
	e, ok := s.pullsCache[prj.ID]
	s.pullsMu.Unlock()
	switch age := now.Sub(e.at); {
	case !ok || e.failed && (retry || e.pulls == nil && age >= pullsFailTTL):
		ch := s.fetchPulls(prj.ID)
		select {
		case res := <-ch:
			e = res.Val.(pullsEntry)
		case <-time.After(pullsWait):
			e.pending = true
			s.background(func(ctx context.Context) {
				select {
				case <-ch:
					s.changed(prj.ID)
				case <-ctx.Done():
				}
			})
		case <-ctx.Done():
			e.failed = true
		}
	case !e.failed && age >= pullsTTL, e.failed && age >= pullsFailTTL:
		old := e
		ch := s.fetchPulls(prj.ID)
		s.background(func(ctx context.Context) {
			select {
			case res := <-ch:
				if e := res.Val.(pullsEntry); e.failed != old.failed || !reflect.DeepEqual(old.pulls, e.pulls) {
					s.changed(prj.ID)
				}
			case <-ctx.Done():
			}
		})
	}
	if !e.failed && !e.pending {
		if e.pulls == nil {
			return nil, apigen.RepoPullNone, nil
		}
		return e.pulls, apigen.RepoPullLive, nil
	}
	pulls, got := e.pulls, e.got.UnixMilli()
	if pulls == nil {
		pulls, got = s.storedPulls(ctx, prj)
	}
	if e.pending {
		return pulls, apigen.RepoPullPending, nil
	}
	issue := &apigen.ProjectRepoPullsIssue{Reason: cmp.Or(e.reason, apigen.RepoPullsUnreachable)}
	if len(pulls) > 0 {
		issue.At = &got
	}
	return pulls, apigen.RepoPullStored, issue
}

// storedPulls 是 webhook 存在库里的、各分支最近的 PR，以及其中最晚一条是什么时候收到的。
func (s *Service) storedPulls(ctx context.Context, prj db.Project) (map[string]apigen.ProjectRepoPull, int64) {
	stored, at := map[string]apigen.ProjectRepoPull{}, int64(0)
	if prj.GithubRepoID == nil {
		return stored, at
	}
	rows, err := s.st.Reader().ListRepoPulls(ctx, *prj.GithubRepoID)
	if err != nil {
		slog.Warn("读取库里的 PR", "project", prj.ID, "err", err)
	}
	for _, p := range rows { // 编号从小到大：同一分支留最新的
		v := apigen.ProjectRepoPull{Number: int(p.Number), Title: p.Title, State: apigen.ProjectRepoPullState(p.State), Draft: p.Draft, URL: p.HtmlUrl}
		if p.Checks != nil {
			v.Checks = &apigen.ProjectRepoChecks{State: apigen.ProjectRepoChecksState(*p.Checks)}
		}
		stored[p.HeadRef] = v
		at = max(at, p.UpdatedAt)
	}
	return stored, at
}

// pullsReason 把查询失败归成页面上说得清的几种。
func pullsReason(err error) apigen.ProjectRepoPullsIssueReason {
	var limited interface{ RateLimited() bool }
	var gone interface{ NotConnected() bool }
	switch {
	case errors.As(err, &limited) && limited.RateLimited():
		return apigen.RepoPullsRateLimited
	case errors.As(err, &gone) && gone.NotConnected():
		return apigen.RepoPullsNotConnected
	case errors.Is(err, context.DeadlineExceeded):
		return apigen.RepoPullsTimeout
	}
	return apigen.RepoPullsUnreachable
}

// fetchPulls 在后台问一次 GitHub 并记进缓存；同一项目并发时只问一次。
func (s *Service) fetchPulls(projectID string) <-chan singleflight.Result {
	return s.pullsGroup.DoChan(projectID, func() (any, error) {
		ctx, cancel := context.WithTimeout(s.ctx, pullsTimeout)
		defer cancel()
		pulls, err := s.gh.BranchPulls(ctx, projectID)
		now := s.cfg.Now()
		e := pullsEntry{pulls: pulls, at: now, got: now}
		if err != nil {
			slog.Warn("查各分支的 PR", "project", projectID, "err", err)
		}
		s.pullsMu.Lock()
		if err != nil {
			// 旧结果仍比库里存的全
			old := s.pullsCache[projectID]
			e = pullsEntry{pulls: old.pulls, at: now, got: old.got, failed: true, reason: pullsReason(err)}
		}
		if len(s.pullsCache) >= pullsCacheMax {
			clear(s.pullsCache)
		}
		s.pullsCache[projectID] = e
		s.pullsMu.Unlock()
		return e, nil
	})
}
