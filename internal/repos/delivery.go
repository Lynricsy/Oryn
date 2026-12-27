package repos

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/github/ghhistory"
)

const (
	deliveryFileName = "oryn-delivery" // 镜像目录里的缓存文件：随镜像一起删除
	deliveryTTL      = 10 * time.Minute
	deliveryTimeout  = 5 * time.Minute         // 补一轮的时限
	deliverySpan     = 26 * 7 * 24 * time.Hour // PR 看近半年的
	deliveryPages    = 20                      // PR 至多取几页（每页 50 个）
	deliveryRuns     = 500                     // 检查看最近多少次运行
	deliveryParallel = 6                       // 同时取几次运行的检查
	deliveryRecent   = 8                       // 每项检查列出最近几次失败
	checkMin         = 20                      // 跑过的次数少于这个的检查不列：说明不了什么
)

// deliveryLine 是缓存文件的一行：一个合入的 PR 或一次跑完的工作流，同一个后写的为准（重跑过、又有新动静）。
type deliveryLine struct {
	Pull *ghhistory.Pull `json:"p,omitempty"`
	Run  *ghhistory.Run  `json:"r,omitempty"`
	// Got 是完整取过一轮的时刻（毫秒）；没有它时存着的可能只是中途失败的一部分
	Got int64 `json:"g,omitempty"`
}

// deliveryState 是一个镜像存下来的 PR 与检查，以及最近一轮补得怎样。
type deliveryState struct {
	mu      sync.Mutex
	loaded  bool
	gone    bool // 镜像已删（换了仓库地址）：在途的那一轮不再写
	pulls   map[int]ghhistory.Pull
	runs    map[int64]ghhistory.Run
	running bool
	// partial：上次完整取过之后，有一轮只补了一部分（或缓存里有读不懂的行），下一轮要从头走完
	partial bool
	// asked 是上一轮结束的时刻；got 是上一次补成功的时刻
	asked, got time.Time
	reason     apigen.ProjectRepoPullsIssueReason
}

func (s *Service) deliveryOf(dir string) *deliveryState {
	s.analysisMu.Lock()
	defer s.analysisMu.Unlock()
	d := s.deliveries[dir]
	if d == nil {
		d = &deliveryState{pulls: map[int]ghhistory.Pull{}, runs: map[int64]ghhistory.Run{}}
		s.deliveries[dir] = d
	}
	return d
}

// dropDelivery 忘掉一个镜像的 PR 与检查：镜像删了，再建的可能是另一个仓库。
func (s *Service) dropDelivery(dir string) {
	s.analysisMu.Lock()
	d := s.deliveries[dir]
	delete(s.deliveries, dir)
	s.analysisMu.Unlock()
	if d != nil {
		d.mu.Lock()
		d.gone = true
		d.mu.Unlock()
	}
}

// load 首次使用时读缓存文件；读不懂的行跳过，之后会重取。调用方须持有 d.mu。
func (d *deliveryState) load(dir string) {
	if d.loaded {
		return
	}
	d.loaded = true
	b, err := os.ReadFile(filepath.Join(dir, deliveryFileName))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("读取 PR 与检查的缓存", "dir", dir, "err", err)
		}
		return
	}
	for line := range bytes.Lines(b) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		d.partial = true
		var l deliveryLine
		if json.Unmarshal(line, &l) != nil {
			continue
		}
		if l.Pull != nil {
			d.pulls[l.Pull.Number] = *l.Pull
		}
		if l.Run != nil {
			d.runs[l.Run.ID] = *l.Run
		}
		if l.Got > 0 {
			d.got, d.partial = time.UnixMilli(l.Got), false
		}
	}
}

// put 存下新取到的，返回有没有变化。
func (d *deliveryState) put(dir string, lines []deliveryLine) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.gone {
		return false
	}
	var buf bytes.Buffer
	for _, l := range lines {
		if l.Pull != nil {
			if old, ok := d.pulls[l.Pull.Number]; ok && old == *l.Pull {
				continue
			}
			d.pulls[l.Pull.Number] = *l.Pull
		}
		if l.Run != nil {
			d.runs[l.Run.ID] = *l.Run
		}
		b, err := json.Marshal(l)
		if err != nil {
			slog.Warn("写入 PR 与检查的缓存", "dir", dir, "err", err)
			continue
		}
		// 每行前面都换行：上次写到一半的残行不会和这次的接在一起
		buf.WriteByte('\n')
		buf.Write(b)
	}
	if buf.Len() == 0 {
		return false
	}
	buf.WriteByte('\n')
	if err := appendFile(filepath.Join(dir, deliveryFileName), buf.Bytes()); err != nil {
		slog.Warn("写入 PR 与检查的缓存", "dir", dir, "err", err)
	}
	return true
}

// Delivery 返回近半年合入的 PR 各花了多久、最近的检查常不常失败。都从 GitHub 取，在后台补：第一次 pending 为 true，
// 之后先给存着的、过期了再补新的，补完经 WS 通知。没取到时 issue 写原因，retry 为真时马上再取一次。
func (s *Service) Delivery(ctx context.Context, projectID string, retry bool) (apigen.ProjectRepoDelivery, error) {
	ctx = browsing(ctx)
	out := apigen.ProjectRepoDelivery{Pulls: []apigen.ProjectRepoDeliveryPull{}, Checks: []apigen.ProjectRepoCheckStat{}}
	r, err := s.openRead(ctx, projectID)
	if err != nil {
		return out, err
	}
	if s.gh == nil {
		return out, nil
	}
	d := s.deliveryOf(r.dir)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.load(r.dir)
	now := s.cfg.Now()
	due := now.Sub(d.asked) >= deliveryTTL
	if d.reason != "" {
		due = retry || now.Sub(d.asked) >= pullsFailTTL
	}
	if due && !d.running {
		d.running = s.background(func(ctx context.Context) { s.fetchDelivery(ctx, projectID, r.dir, d) })
	}
	out.Updating = d.running
	out.Pending = d.running && d.got.IsZero()
	if d.reason != "" && !out.Pending {
		out.Issue = &apigen.ProjectRepoPullsIssue{Reason: d.reason}
		if !d.got.IsZero() {
			out.Issue.At = new(d.got.UnixMilli())
		}
	}
	oldest := now.Add(-deliverySpan).UnixMilli()
	for _, p := range d.pulls {
		if p.Merged >= oldest {
			out.Pulls = append(out.Pulls, deliveryPull(p))
		}
	}
	slices.SortFunc(out.Pulls, func(a, b apigen.ProjectRepoDeliveryPull) int { return cmp.Compare(b.MergedAt, a.MergedAt) })
	runs := slices.SortedFunc(maps.Values(d.runs), func(a, b ghhistory.Run) int { return cmp.Compare(b.At, a.At) })
	runs = runs[:min(len(runs), deliveryRuns)]
	out.Runs = len(runs)
	out.Checks = checkStats(runs, d.pulls)
	return out, nil
}

// deliveryPull 让几个时刻依次不倒退：变基、强推会让提交时间晚于合入，检查可能在最后一个提交之前就跑完。
func deliveryPull(p ghhistory.Pull) apigen.ProjectRepoDeliveryPull {
	pushed := min(p.Pushed, p.Merged)
	first := min(p.First, pushed)
	return apigen.ProjectRepoDeliveryPull{
		Number: p.Number, FirstCommitAt: first, LastCommitAt: pushed, CheckedAt: max(pushed, min(p.Checked, p.Merged)), MergedAt: p.Merged,
	}
}

// checkStats 按名字汇总各项检查：一次运行算一次，重跑过的看有没有失败过、最后过没过，耗时取最长的那次。
func checkStats(runs []ghhistory.Run, pulls map[int]ghhistory.Pull) []apigen.ProjectRepoCheckStat {
	byBranch := map[string][]ghhistory.Pull{}
	for _, p := range pulls {
		byBranch[p.Branch] = append(byBranch[p.Branch], p)
	}
	// 分支名会重复用：算到运行之后最早合入的那个 PR 上；之后没有合入的，就是还没合的
	pullOf := func(r ghhistory.Run) int {
		var hit ghhistory.Pull
		for _, p := range byBranch[r.Branch] {
			if p.Merged >= r.At && (hit.Number == 0 || p.Merged < hit.Merged) {
				hit = p
			}
		}
		return hit.Number
	}
	type acc struct {
		apigen.ProjectRepoCheckStat
		secs []int
	}
	by := map[string]*acc{}
	for _, r := range runs {
		type one struct {
			failed, passed bool // passed：最后一次过了
			last, secs     int
		}
		jobs := map[string]*one{}
		for _, j := range r.Jobs {
			if strings.Contains(j.Name, "${{") { // 整个矩阵都没跑起来时，名字没有展开
				continue
			}
			o := jobs[j.Name]
			if o == nil {
				o = &one{}
				jobs[j.Name] = o
			}
			o.failed = o.failed || j.Failed
			o.secs = max(o.secs, j.Seconds)
			if j.Attempt >= o.last {
				o.last, o.passed = j.Attempt, !j.Failed
			}
		}
		for name, o := range jobs {
			a := by[name]
			if a == nil {
				a = &acc{ProjectRepoCheckStat: apigen.ProjectRepoCheckStat{Name: name, FailedPulls: []int{}}}
				by[name] = a
			}
			a.Runs++
			a.secs = append(a.secs, o.secs)
			if !o.failed {
				continue
			}
			a.Failed++
			if o.passed {
				a.Flaky++
			}
			if n := pullOf(r); n > 0 && len(a.FailedPulls) < deliveryRecent && !slices.Contains(a.FailedPulls, n) {
				a.FailedPulls = append(a.FailedPulls, n)
			}
		}
	}
	out := []apigen.ProjectRepoCheckStat{}
	for _, a := range by {
		if a.Runs < checkMin {
			continue
		}
		slices.Sort(a.secs)
		at := func(tenths int) int { return a.secs[min(len(a.secs)-1, len(a.secs)*tenths/10)] }
		a.FastSeconds, a.TypicalSeconds, a.SlowSeconds = at(1), (a.secs[(len(a.secs)-1)/2]+a.secs[len(a.secs)/2])/2, at(9)
		out = append(out, a.ProjectRepoCheckStat)
	}
	slices.SortFunc(out, func(a, b apigen.ProjectRepoCheckStat) int {
		return cmp.Or(cmp.Compare(b.Failed, a.Failed), cmp.Compare(b.TypicalSeconds, a.TypicalSeconds), strings.Compare(a.Name, b.Name))
	})
	return out
}

// fetchDelivery 补一轮：取到的随时存下来，中途失败时下一轮接着补。
func (s *Service) fetchDelivery(ctx context.Context, projectID, dir string, d *deliveryState) {
	ctx, cancel := context.WithTimeout(ctx, deliveryTimeout)
	defer cancel()
	d.mu.Lock()
	whole := !d.got.IsZero() && !d.partial // 完整取过：遇到整页都存过的就不用再往前
	d.mu.Unlock()
	changed, err := s.fetchPullHistory(ctx, projectID, dir, d, whole)
	if err == nil {
		var more bool
		more, err = s.fetchRuns(ctx, projectID, dir, d)
		changed = changed || more
	}
	if s.ctx.Err() != nil {
		return // 正在关停
	}
	now := s.cfg.Now()
	if err == nil && (changed || !whole) {
		d.put(dir, []deliveryLine{{Got: now.UnixMilli()}})
	}
	d.mu.Lock()
	d.running, d.asked, d.reason = false, now, ""
	if err != nil {
		slog.Warn("查合入的 PR 与检查", "project", projectID, "err", err)
		d.reason, d.partial = pullsReason(err), true
	} else {
		d.got, d.partial = now, false
	}
	d.mu.Unlock()
	if changed || !whole || err != nil {
		s.changed(projectID)
	}
}

func (s *Service) fetchPullHistory(ctx context.Context, projectID, dir string, d *deliveryState, whole bool) (changed bool, err error) {
	oldest := s.cfg.Now().Add(-deliverySpan).UnixMilli()
	after := ""
	for range deliveryPages {
		pulls, next, _, err := s.gh.MergedPulls(ctx, projectID, after)
		if err != nil {
			return changed, err
		}
		lines := []deliveryLine{}
		old := true
		for _, p := range pulls {
			lines = append(lines, deliveryLine{Pull: &p})
			old = old && p.Merged < oldest
		}
		fresh := d.put(dir, lines)
		changed = changed || fresh
		// 按最近有动静排序：整页都存过，后面的也都存过了
		if next == "" || whole && !fresh || old {
			break
		}
		after = next
	}
	return changed, nil
}

func (s *Service) fetchRuns(ctx context.Context, projectID, dir string, d *deliveryState) (changed bool, err error) {
	seen := 0
	for page := 1; seen < deliveryRuns; page++ {
		runs, more, err := s.gh.FinishedRuns(ctx, projectID, page)
		if err != nil {
			return changed, err
		}
		runs = runs[:min(len(runs), deliveryRuns-seen)]
		seen += len(runs)
		d.mu.Lock()
		miss := slices.DeleteFunc(slices.Clone(runs), func(r ghhistory.Run) bool {
			old, ok := d.runs[r.ID]
			return ok && old.Attempt >= r.Attempt
		})
		d.mu.Unlock()
		for part := range slices.Chunk(miss, 5*deliveryParallel) {
			g, gctx := errgroup.WithContext(ctx)
			g.SetLimit(deliveryParallel)
			for i := range part {
				g.Go(func() (err error) {
					part[i].Jobs, err = s.gh.RunJobs(gctx, projectID, part[i].ID)
					return err
				})
			}
			if err := g.Wait(); err != nil {
				return changed, err
			}
			lines := make([]deliveryLine, len(part))
			for i := range part {
				lines[i].Run = &part[i]
			}
			d.put(dir, lines)
			changed = true
		}
		// 每一页都要看：旧的运行也可能刚重跑过。只有变了的才取各项检查
		if !more {
			break
		}
	}
	return changed, nil
}
