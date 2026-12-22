package github

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 共享的 CI 等待与确认（github_ci_status / github_ci_ack）：agent 在回合里等 PR 的 CI 时用 omp 工具 github_ci_wait
// 循环调用 github_ci_status，而不是自己 `gh pr checks --watch`。等待结束时（final）返回的失败运行、以及 agent 用
// github_ci_ack 确认的失败运行记入线程的已知集合（github_seen），之后的 CI 回流不再重复列出它们。

// 已知集合的来源（github_seen.source；seenDelivered 见 ciseen.go，出站代理的 egress 由出站代理那边定义）。
const (
	seenWait = "wait"
	seenAck  = "ack"
)

// CI 工具的错误码。
const (
	codeNoPR        = "no_pr"
	codeAmbiguousPR = "ambiguous_pr"
)

const (
	// ciMaxWait 是 github_ci_status 一次长轮询的最长等待（秒）；ctl github.call 整体上限 2 分钟。
	ciMaxWait = 50
	// ciPollInterval 是长轮询期间没有 CI 事件时现查的间隔（每次 4 个请求：PR、检查运行、提交状态、Actions 运行）。
	ciPollInterval = 20 * time.Second
	// ciRunPages / ciStatusPages 是检查运行、提交状态至多翻页数（每页 100）。更多时列表不完整（Incomplete）：
	// 不判「全部通过」、等待不结束、回流不据此判定失败已消失。
	ciRunPages    = 10
	ciStatusPages = 3
	// ciLogJobs / ciLogLines / ciLogBytes：final 时至多给这么多个 Actions 失败项附日志尾，每项末尾这么多行、这么多字节。
	ciLogJobs  = 3
	ciLogLines = 80
	ciLogBytes = 8 << 10
	// ciMaxAckIDs 是 github_ci_ack 一次至多确认的 id 数。
	ciMaxAckIDs = 100
)

// ciStatusDetails 是 github_ci_status 的 details（字段名与网页、oryn-orb.ts 的 CIStatusDetails 一致）。
type ciStatusDetails struct {
	Repo     string      `json:"repo"`
	Number   int64       `json:"number"`
	Title    string      `json:"title"`
	URL      string      `json:"url"`
	HeadSHA  string      `json:"headSha"`
	PRState  string      `json:"prState"` // open | closed | merged
	State    string      `json:"state"`   // none | pending | success | failure
	Version  string      `json:"version"`
	Checks   []ciCheck   `json:"checks"`
	Counts   ciCounts    `json:"counts"`
	Failures []ciFailure `json:"failures,omitempty"`
	// Incomplete 表示 GitHub 报告的检查（或头提交上的 Actions 运行）比列出的多：没有失败时 State 留在 pending，等待不结束。
	Incomplete bool `json:"incomplete,omitempty"`
	// ActiveRuns 是头提交上还没结束的 Actions 运行。重跑（gh run rerun）刚开始时运行已回到排队，检查运行列表
	// （filter=latest）却可能还没有它的 job，只看检查运行会误判「全部通过」；有未结束的运行时没有失败则 State 为 pending。
	ActiveRuns []ciRun `json:"activeRuns,omitempty"`
}

// ciRun 是头提交上一次还没结束的 Actions 运行；Status 取 GitHub 原值（queued / in_progress / waiting / requested / pending）。
type ciRun struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Attempt int    `json:"attempt"`
	URL     string `json:"url"`
}

// ciCheck 是一项检查运行（check run 或提交状态）。job 是 Actions job id（即检查运行 id；不是 Actions 时为 0）。
type ciCheck struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Workflow    string `json:"workflow,omitempty"`
	Status      string `json:"status"` // queued | in_progress | completed
	Conclusion  string `json:"conclusion,omitempty"`
	URL         string `json:"url"`
	StartedAt   int64  `json:"startedAt,omitempty"`
	CompletedAt int64  `json:"completedAt,omitempty"`
	job         int64
}

// failed 报告检查运行是否已完成且失败（与 CI 回流的判定一致：check run 的 failedConclusions，提交状态的 failure / error）。
func (c ciCheck) failed() bool {
	return c.Status == "completed" && (failedConclusions[c.Conclusion] || c.Conclusion == "error")
}

type ciCounts struct {
	Total      int `json:"total"`
	Queued     int `json:"queued"`
	InProgress int `json:"inProgress"`
	Success    int `json:"success"`
	Failure    int `json:"failure"`
	Skipped    int `json:"skipped"`
	Neutral    int `json:"neutral"`
}

type ciFailure struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Conclusion   string `json:"conclusion"`
	URL          string `json:"url"`
	LogTail      string `json:"logTail,omitempty"`
	LogTruncated bool   `json:"logTruncated,omitempty"`
	logErr       string
}

// ciTarget 是一次 CI 工具调用对准的 PR。
type ciTarget struct {
	repoID, number int64
	full, slot     string
}

// ciSnapshot 是 PR 头提交上的 CI 现状；notes 是要写进文本的截断说明。
type ciSnapshot struct {
	d     ciStatusDetails
	notes []string
}

// running 报告是否还有排队或运行中的检查或 Actions 运行、还没有任何检查（CI 可能尚未开始），或列表不完整（不能判定已结束）。
func (s ciSnapshot) running() bool {
	return s.d.Counts.Total == 0 || s.d.Counts.Queued+s.d.Counts.InProgress > 0 || s.d.Incomplete || len(s.d.ActiveRuns) > 0
}

// ciWaiter 是一次长轮询的唤醒登记；sha 为空表示还不知道头提交，该仓库的任何 CI 事件都唤醒它。受 Service.mu 保护。
type ciWaiter struct {
	repoID int64
	sha    string
	ch     chan struct{}
}

func (s *Service) addCIWaiter(w *ciWaiter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ciWaiters == nil {
		s.ciWaiters = map[*ciWaiter]struct{}{}
	}
	s.ciWaiters[w] = struct{}{}
}

func (s *Service) removeCIWaiter(w *ciWaiter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ciWaiters, w)
}

func (s *Service) setCIWaiterSHA(w *ciWaiter, sha string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.sha = sha
}

// wakeCIWaiters 在提交 sha 的 CI 有变化（check_suite / status 事件）时唤醒等它的长轮询。
func (s *Service) wakeCIWaiters(repoID int64, sha string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for w := range s.ciWaiters {
		if w.repoID == repoID && (w.sha == "" || w.sha == sha) {
			select {
			case w.ch <- struct{}{}:
			default:
			}
		}
	}
}

// ---------- github_ci_status ----------

// toolCIStatus 实现 github_ci_status：PR 头提交上的检查运行现状。since 等于当前 version、CI 还没结束时长轮询至多
// waitSeconds 秒，期间收到该提交的 CI 事件就提前重查，否则每 ciPollInterval 现查一次。final 时给失败项附日志尾，
// 并把返回的全部已完成失败运行记入已知集合（source wait）。
func (s *Service) toolCIStatus(ctx context.Context, threadID string, params map[string]any) (apigen.LinkCtlGithubCallResult, error) {
	var p struct {
		Number      int64  `json:"number"`
		Repo        string `json:"repo"`
		WaitSeconds int    `json:"waitSeconds"`
		Since       string `json:"since"`
		Final       bool   `json:"final"`
		// Head 是等待方钉住的头提交：final 只在现查到的头提交等于它、PR 仍打开时把失败记入已知集合。
		// 等待期间有新 push 时，新提交的失败不能在等待方没看到的情况下被记成已看过。
		Head string `json:"head"`
	}
	if err := decodeParams(params, &p); err != nil {
		return apigen.LinkCtlGithubCallResult{}, err
	}
	if p.WaitSeconds < 0 || p.WaitSeconds > ciMaxWait {
		return apigen.LinkCtlGithubCallResult{}, errf(codeInvalidParams, fmt.Sprintf("waitSeconds 必须在 0 到 %d 之间", ciMaxWait))
	}
	tgt, err := s.ciTarget(ctx, threadID, p.Repo, p.Number)
	if err != nil {
		return apigen.LinkCtlGithubCallResult{}, err
	}
	snap, err := s.ciWait(ctx, tgt, p.Since, time.Duration(p.WaitSeconds)*time.Second)
	if err != nil {
		return apigen.LinkCtlGithubCallResult{}, err
	}
	if p.Final {
		s.ciFailures(ctx, tgt, &snap)
		if p.Head != "" && strings.EqualFold(p.Head, snap.d.HeadSHA) && snap.d.PRState == "open" {
			var keys []string
			for _, f := range snap.d.Failures {
				keys = append(keys, f.ID)
			}
			s.markSeen(ctx, threadID, tgt.repoID, tgt.number, snap.d.HeadSHA, seenWait, keys)
		}
	}
	details, err := toDetails(snap.d)
	if err != nil {
		return apigen.LinkCtlGithubCallResult{}, err
	}
	return apigen.LinkCtlGithubCallResult{Text: ciText(snap), Details: details}, nil
}

// ciWait 取一次现状；since 等于它的 version、PR 仍打开且 CI 还没结束时等到有变化、wait 用完或 ctx 取消。
func (s *Service) ciWait(ctx context.Context, tgt ciTarget, since string, wait time.Duration) (ciSnapshot, error) {
	w := &ciWaiter{repoID: tgt.repoID, ch: make(chan struct{}, 1)}
	if since != "" && wait > 0 {
		// 先登记再现查：现查之后到达的事件一定能唤醒它
		s.addCIWaiter(w)
		defer s.removeCIWaiter(w)
	}
	deadline := s.now().Add(wait)
	for {
		snap, err := s.ciSnapshot(ctx, tgt)
		if err != nil {
			return snap, err
		}
		left := deadline.Sub(s.now())
		if since == "" || snap.d.Version != since || snap.d.PRState != "open" || !snap.running() || left <= 0 {
			return snap, nil
		}
		s.setCIWaiterSHA(w, snap.d.HeadSHA)
		tick := make(chan struct{}, 1)
		stop := s.cfg.AfterFunc(min(ciPollInterval, left), func() { tick <- struct{}{} })
		select {
		case <-w.ch:
		case <-tick:
		case <-ctx.Done():
			stop()
			return snap, ctx.Err()
		}
		stop()
	}
}

// ciTarget 定位调用对准的 PR：给了 number 时按 linkedPullRepoID 取仓库；没给时取调用线程未取消关联里打开的 PR
// （给了 repo 时只看该仓库），恰好一个就用它，没有回 no_pr，多个回 ambiguous_pr。
func (s *Service) ciTarget(ctx context.Context, threadID, repo string, number int64) (ciTarget, error) {
	if number < 0 {
		return ciTarget{}, errf(codeInvalidParams, "number 必须是正整数")
	}
	repo = strings.TrimSpace(repo)
	t := ciTarget{number: number}
	if number == 0 {
		rows, err := s.st.Q.ListThreadPulls(ctx, threadID)
		if err != nil {
			return t, err
		}
		var open []db.ListThreadPullsRow
		for _, r := range rows {
			if r.State == "open" && (repo == "" || strings.EqualFold(r.RepoFullName, repo)) {
				open = append(open, r)
			}
		}
		switch len(open) {
		case 0:
			return t, errf(codeNoPR, "no open pull request is linked to this thread; pass number (and repo for a pull request in another repository)")
		case 1:
			t.repoID, t.number, t.full = open[0].RepoID, open[0].Number, open[0].RepoFullName
		default:
			names := make([]string, len(open))
			for i, r := range open {
				names[i] = fmt.Sprintf("%s#%d", r.RepoFullName, r.Number)
			}
			return t, errf(codeAmbiguousPR, "several open pull requests are linked to this thread ("+strings.Join(names, ", ")+"); pass number")
		}
	} else {
		id, err := s.linkedPullRepoID(ctx, threadID, repo, number)
		if err != nil {
			return t, err
		}
		t.repoID = id
		switch pull, err := s.st.Q.GetGithubPull(ctx, db.GetGithubPullParams{RepoID: id, Number: number}); {
		case err == nil:
			t.full = pull.RepoFullName
		case !isNoRows(err):
			return t, err
		}
		if t.full == "" {
			if t.full, err = s.repoFullName(ctx, id); err != nil {
				return t, err
			}
		}
		if t.full == "" {
			return t, errf("not_found", fmt.Sprintf("pull request #%d is not known to Oryn; pass repo", number))
		}
	}
	slot, err := s.repoSlot(ctx, t.repoID, threadID)
	if err != nil {
		return t, err
	}
	t.slot = slot
	return t, nil
}

// ciSnapshot 现查 PR（状态与头提交）及其头提交上的检查运行与提交状态。
func (s *Service) ciSnapshot(ctx context.Context, tgt ciTarget) (ciSnapshot, error) {
	var pr struct {
		Title   string `json:"title"`
		State   string `json:"state"`
		Merged  bool   `json:"merged"`
		HTMLURL string `json:"html_url"`
		Head    struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := s.callAs(ctx, tgt.slot, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", tgt.full, tgt.number), nil, &pr); err != nil {
		return ciSnapshot{}, err
	}
	snap := ciSnapshot{d: ciStatusDetails{
		Repo: tgt.full, Number: tgt.number, Title: pr.Title, URL: pr.HTMLURL, HeadSHA: strings.ToLower(pr.Head.SHA), PRState: pr.State,
		Checks: []ciCheck{},
	}}
	if pr.Merged {
		snap.d.PRState = "merged"
	}
	checks, complete, err := s.commitChecks(ctx, tgt.slot, tgt.full, snap.d.HeadSHA)
	if err != nil {
		return snap, err
	}
	snap.d.Checks = append(snap.d.Checks, checks...)
	if !complete {
		snap.d.Incomplete = true
		snap.notes = append(snap.notes, fmt.Sprintf("GitHub reports more checks than the %d listed; the overall state stays pending until the list is complete (gh pr checks %d shows all).", len(checks), tgt.number))
	}
	runs, complete, err := s.activeRuns(ctx, tgt.slot, tgt.full, snap.d.HeadSHA)
	if err != nil {
		return snap, err
	}
	snap.d.ActiveRuns = runs
	if !complete {
		snap.d.Incomplete = true
		snap.notes = append(snap.notes, fmt.Sprintf("GitHub reports more than %d workflow runs on this commit; the overall state stays pending (gh run list --commit %s shows all).", ciRunsPerPage, snap.d.HeadSHA))
	}
	summarizeChecks(&snap.d)
	return snap, nil
}

// ciRunsPerPage 是 activeRuns 取的 Actions 运行数（一页）；一个提交上的运行超过它时列表不完整。
const ciRunsPerPage = 100

// activeRuns 以槽位 slot 的令牌列出提交 sha 上还没结束的 Actions 运行（按名称、id 排序）。complete 为假表示提交上的运行
// 比取到的一页多，没取到的可能还在跑。
func (s *Service) activeRuns(ctx context.Context, slot, repo, sha string) (runs []ciRun, complete bool, err error) {
	var page struct {
		TotalCount int `json:"total_count"`
		Runs       []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			RunAttempt int    `json:"run_attempt"`
			HTMLURL    string `json:"html_url"`
		} `json:"workflow_runs"`
	}
	if err := s.callAs(ctx, slot, http.MethodGet, fmt.Sprintf("/repos/%s/actions/runs?head_sha=%s&per_page=%d", repo, sha, ciRunsPerPage), nil, &page); err != nil {
		return nil, false, err
	}
	for _, r := range page.Runs {
		if r.Status != "completed" {
			runs = append(runs, ciRun{ID: r.ID, Name: r.Name, Status: r.Status, Attempt: r.RunAttempt, URL: r.HTMLURL})
		}
	}
	slices.SortFunc(runs, func(a, b ciRun) int { return cmp.Or(strings.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	return runs, len(page.Runs) >= page.TotalCount, nil
}

// commitChecks 以槽位 slot 的令牌列出提交 sha 上的检查运行（每项检查最近一次运行）与提交状态，按 API 顺序。
// 翻页至多 ciRunPages / ciStatusPages 页；complete 为假表示 GitHub 报告的总数比取到的多，调用方不能据此判定
// 「全部通过」或「失败已消失」。
func (s *Service) commitChecks(ctx context.Context, slot, repo, sha string) (checks []ciCheck, complete bool, err error) {
	base := fmt.Sprintf("/repos/%s/commits/%s", repo, sha)
	runsDone := false
	for page := 1; page <= ciRunPages && !runsDone; page++ {
		var runs struct {
			TotalCount int `json:"total_count"`
			CheckRuns  []struct {
				ID          int64   `json:"id"`
				Name        string  `json:"name"`
				Status      string  `json:"status"`
				Conclusion  *string `json:"conclusion"`
				HTMLURL     string  `json:"html_url"`
				DetailsURL  string  `json:"details_url"`
				StartedAt   *string `json:"started_at"`
				CompletedAt *string `json:"completed_at"`
				App         *struct {
					Slug string `json:"slug"`
				} `json:"app"`
			} `json:"check_runs"`
		}
		if err := s.callAs(ctx, slot, http.MethodGet, fmt.Sprintf("%s/check-runs?filter=latest&per_page=100&page=%d", base, page), nil, &runs); err != nil {
			return nil, false, err
		}
		for _, r := range runs.CheckRuns {
			c := ciCheck{
				ID: checkRunKey(r.ID), Name: r.Name, Status: r.Status, Conclusion: deref(r.Conclusion),
				URL: cmp.Or(r.HTMLURL, r.DetailsURL), StartedAt: parseMs(r.StartedAt), CompletedAt: parseMs(r.CompletedAt),
			}
			if c.Status != "completed" && c.Status != "in_progress" {
				c.Status = "queued" // queued，以及 waiting / requested / pending（等部署保护、等调度）
			}
			if r.App != nil && r.App.Slug == "github-actions" {
				c.job = r.ID // Actions 的检查运行 id 就是 job id
			}
			checks = append(checks, c)
		}
		// 取到的达到 total_count 才算完整；空页而数目不足时停止，列表不完整
		runsDone = len(checks) >= runs.TotalCount
		if len(runs.CheckRuns) == 0 {
			break
		}
	}
	nRuns := len(checks)
	statusesDone := false
	for page := 1; page <= ciStatusPages && !statusesDone; page++ {
		var st struct {
			TotalCount int `json:"total_count"`
			Statuses   []struct {
				ID        int64   `json:"id"`
				Context   string  `json:"context"`
				State     string  `json:"state"`
				TargetURL *string `json:"target_url"`
				CreatedAt *string `json:"created_at"`
				UpdatedAt *string `json:"updated_at"`
			} `json:"statuses"`
		}
		if err := s.callAs(ctx, slot, http.MethodGet, fmt.Sprintf("%s/status?per_page=100&page=%d", base, page), nil, &st); err != nil {
			return nil, false, err
		}
		for _, x := range st.Statuses {
			c := ciCheck{ID: statusKey(x.ID), Name: x.Context, URL: deref(x.TargetURL), StartedAt: parseMs(x.CreatedAt)}
			if x.State == "pending" {
				c.Status = "in_progress"
			} else {
				c.Status, c.Conclusion, c.CompletedAt = "completed", x.State, parseMs(x.UpdatedAt)
			}
			checks = append(checks, c)
		}
		statusesDone = len(checks)-nRuns >= st.TotalCount
		if len(st.Statuses) == 0 {
			break
		}
	}
	return checks, runsDone && statusesDone, nil
}

// summarizeChecks 排序检查（失败 → 运行中 → 排队 → 其余，同组按名称），算出计数、总体状态与 version。
func summarizeChecks(d *ciStatusDetails) {
	rank := func(c ciCheck) int {
		switch {
		case c.failed():
			return 0
		case c.Status == "in_progress":
			return 1
		case c.Status == "queued":
			return 2
		}
		return 3
	}
	slices.SortStableFunc(d.Checks, func(a, b ciCheck) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(a.Name, b.Name), strings.Compare(a.ID, b.ID))
	})
	d.Counts = ciCounts{Total: len(d.Checks)}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%t\x00", d.HeadSHA, d.PRState, d.Incomplete)
	for _, c := range d.Checks {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", c.ID, c.Status, c.Conclusion)
		switch {
		case c.Status == "queued":
			d.Counts.Queued++
		case c.Status == "in_progress":
			d.Counts.InProgress++
		case c.failed():
			d.Counts.Failure++
		case c.Conclusion == "success":
			d.Counts.Success++
		case c.Conclusion == "skipped":
			d.Counts.Skipped++
		default:
			d.Counts.Neutral++
		}
	}
	for _, r := range d.ActiveRuns {
		fmt.Fprintf(h, "run\x00%d\x00%s\x00%d\x00", r.ID, r.Status, r.Attempt)
	}
	d.Version = hex.EncodeToString(h.Sum(nil))[:16]
	switch {
	case d.Counts.Failure > 0:
		d.State = "failure"
	case d.Counts.Queued+d.Counts.InProgress > 0 || d.Incomplete || len(d.ActiveRuns) > 0:
		// 列表不完整时没列出的检查可能还在跑或失败；运行未结束时它的 job 可能还没出现在检查运行里。都不判 none / success
		d.State = "pending"
	case d.Counts.Total == 0:
		d.State = "none"
	default:
		d.State = "success"
	}
}

// ciFailures 列出已完成的失败运行，给前 ciLogJobs 个 Actions 失败项附日志尾（读不到时记下原因，不让整次调用失败）。
func (s *Service) ciFailures(ctx context.Context, tgt ciTarget, snap *ciSnapshot) {
	logs := 0
	for _, c := range snap.d.Checks {
		if !c.failed() {
			continue
		}
		f := ciFailure{ID: c.ID, Name: c.Name, Conclusion: c.Conclusion, URL: c.URL}
		if c.job != 0 && logs < ciLogJobs {
			logs++
			tail, cut, err := s.ciJobLogTail(ctx, tgt.slot, tgt.full, c.job, ciLogLines, ciLogBytes)
			if err != nil {
				f.logErr = err.Error()
			}
			f.LogTail, f.LogTruncated = tail, cut
		}
		snap.d.Failures = append(snap.d.Failures, f)
	}
}

var errJobLogTooLarge = fmt.Errorf("job log is larger than %d MiB; open the job URL for its end", releaseLogMax>>20)

// ciJobLogTail 以槽位 slot 的令牌下载 Actions job 日志（302 到预签名地址，见 jobLogTail），取末尾至多 maxLines 行、
// maxBytes 字节；cut 表示日志比返回的更长。日志超过 releaseLogMax 时返回 errJobLogTooLarge。
func (s *Service) ciJobLogTail(ctx context.Context, slot, full string, jobID int64, maxLines, maxBytes int) (tail string, cut bool, err error) {
	req, err := s.newRequest(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/actions/jobs/%d/logs", full, jobID), nil)
	if err != nil {
		return "", false, err
	}
	resp, err := s.do(slot, req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	// 多取一行：取满说明前面还有。日志超过 releaseLogMax 时读到的只是开头，没有末尾可给
	body := &countingReader{r: io.LimitReader(resp.Body, releaseLogMax+1)}
	text, err := tailLines(body, maxLines+1)
	if err != nil {
		return "", false, err
	}
	if body.n > releaseLogMax {
		return "", false, errJobLogTooLarge
	}
	lines := strings.Split(text, "\n")
	if len(lines) > maxLines {
		lines, cut = lines[1:], true
	}
	for size := len(strings.Join(lines, "\n")); size > maxBytes && len(lines) > 1; {
		size -= len(lines[0]) + 1
		lines, cut = lines[1:], true
	}
	return strings.Join(lines, "\n"), cut, nil
}

// ciText 是给 agent 的摘要：总体状态与计数，逐项失败（final 时带日志尾），运行中与排队的检查名。
func ciText(snap ciSnapshot) string {
	d := snap.d
	var b strings.Builder
	fmt.Fprintf(&b, "%s#%d %q (%s) at %s: ", d.Repo, d.Number, d.Title, d.PRState, d.HeadSHA[:min(7, len(d.HeadSHA))])
	if d.State == "none" {
		b.WriteString("no checks reported yet.\n")
	} else {
		c := d.Counts
		fmt.Fprintf(&b, "CI %s — %d failed, %d in progress, %d queued, %d passed, %d skipped, %d neutral (%d checks).\n",
			d.State, c.Failure, c.InProgress, c.Queued, c.Success, c.Skipped, c.Neutral, c.Total)
	}
	var running, queued []string
	failures := d.Failures
	for _, c := range d.Checks {
		switch {
		case c.failed():
			if d.Failures == nil {
				failures = append(failures, ciFailure{ID: c.ID, Name: c.Name, Conclusion: c.Conclusion, URL: c.URL})
			}
		case c.Status == "in_progress":
			running = append(running, c.Name)
		case c.Status == "queued":
			queued = append(queued, c.Name)
		}
	}
	if len(failures) > 0 {
		b.WriteString("Failed:\n")
		for _, f := range failures {
			fmt.Fprintf(&b, "- [%s] %s (%s) %s\n", f.ID, f.Name, f.Conclusion, f.URL)
		}
	}
	logless := false
	for _, f := range d.Failures {
		switch {
		case f.logErr != "":
			fmt.Fprintf(&b, "\nThe log of %s could not be read: %s\n", f.Name, f.logErr)
		case f.LogTail != "":
			more := ""
			if f.LogTruncated {
				more = " (earlier lines omitted)"
			}
			fmt.Fprintf(&b, "\nLog tail of %s%s:\n```\n%s\n```\n", f.Name, more, f.LogTail)
		default:
			logless = true
		}
	}
	if logless {
		fmt.Fprintf(&b, "\nLogs are attached for at most %d GitHub Actions jobs. Open the other failures at their URL; for a GitHub Actions job, check_run:<id> is its job id (`gh run view --job <id> --log-failed`).\n", ciLogJobs)
	}
	if len(running) > 0 {
		b.WriteString("In progress: " + strings.Join(running, ", ") + "\n")
	}
	if len(queued) > 0 {
		b.WriteString("Queued: " + strings.Join(queued, ", ") + "\n")
	}
	if len(d.ActiveRuns) > 0 {
		names := make([]string, len(d.ActiveRuns))
		for i, r := range d.ActiveRuns {
			names[i] = fmt.Sprintf("%s (attempt %d, %s)", r.Name, r.Attempt, r.Status)
		}
		b.WriteString("Workflow runs not finished: " + strings.Join(names, ", ") + "\n")
	}
	for _, n := range snap.notes {
		b.WriteString(n + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// ---------- github_ci_ack ----------

// toolCIAck 实现 github_ci_ack：agent 用别的方式确认过的失败运行记入已知集合（source ack），之后不再回流。只记当前头提交上
// 确实存在、已完成且失败的 id，其余列为 ignored。
func (s *Service) toolCIAck(ctx context.Context, threadID string, params map[string]any) (apigen.LinkCtlGithubCallResult, error) {
	var p struct {
		Number int64    `json:"number"`
		Repo   string   `json:"repo"`
		IDs    []string `json:"ids"`
	}
	if err := decodeParams(params, &p); err != nil {
		return apigen.LinkCtlGithubCallResult{}, err
	}
	ids := make([]string, 0, len(p.IDs))
	for _, id := range p.IDs {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > ciMaxAckIDs {
		return apigen.LinkCtlGithubCallResult{}, errf(codeInvalidParams, fmt.Sprintf("ids 必须有 1 到 %d 个检查运行 id", ciMaxAckIDs))
	}
	tgt, err := s.ciTarget(ctx, threadID, p.Repo, p.Number)
	if err != nil {
		return apigen.LinkCtlGithubCallResult{}, err
	}
	snap, err := s.ciSnapshot(ctx, tgt)
	if err != nil {
		return apigen.LinkCtlGithubCallResult{}, err
	}
	recorded, ignored := []string{}, []string{}
	for _, id := range ids {
		if slices.ContainsFunc(snap.d.Checks, func(c ciCheck) bool { return c.ID == id && c.failed() }) {
			recorded = append(recorded, id)
		} else {
			ignored = append(ignored, id)
		}
	}
	if len(recorded) > 0 {
		now := s.nowMs()
		if err := s.st.Tx(ctx, func(q *db.Queries) error {
			for _, k := range recorded {
				if err := q.InsertGithubSeen(ctx, db.InsertGithubSeenParams{
					ThreadID: threadID, RepoID: tgt.repoID, Number: tgt.number, Key: k, HeadSha: snap.d.HeadSHA, Source: seenAck, SeenAt: now,
				}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return apigen.LinkCtlGithubCallResult{}, err
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s#%d at %s: ", tgt.full, tgt.number, snap.d.HeadSHA[:min(7, len(snap.d.HeadSHA))])
	if len(recorded) > 0 {
		fmt.Fprintf(&b, "acknowledged %s; these failures will not be delivered again as GitHub event messages.", strings.Join(recorded, ", "))
	} else {
		b.WriteString("nothing acknowledged.")
	}
	if len(ignored) > 0 {
		fmt.Fprintf(&b, " Ignored %s: not a completed, failed check run on the current head commit.", strings.Join(ignored, ", "))
	}
	return apigen.LinkCtlGithubCallResult{Text: b.String(), Details: map[string]any{"recorded": recorded, "ignored": ignored}}, nil
}

// toDetails 把结构体按 JSON 字段转成 LinkCtlGithubCallResult.details。
func toDetails(v any) (map[string]any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(b, &m)
}

// countingReader 记下读过的字节数。
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	k, err := c.r.Read(p)
	c.n += int64(k)
	return k, err
}

// parseMs 把 GitHub 的 RFC 3339 时间转成毫秒；空或无法解析时为 0。
func parseMs(v *string) int64 {
	if v == nil || *v == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339, *v)
	if err != nil {
		return 0
	}
	return t.UnixMilli()
}
