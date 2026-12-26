package github

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func init() {
	on("check_suite", (*Service).onCheckSuite)
	on("status", (*Service).onStatus)
}

type pullKey struct{ repo, number int64 }

// pendingRollup 是一个已排队（计时中或在任务队列里）的 CI 汇总；fresh 见 scheduleRollup。
type pendingRollup struct{ fresh bool }

// rollupQuery 取 PR 的状态、头提交与其 statusCheckRollup。
const rollupQuery = `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){pullRequest(number:$number){state isDraft updatedAt headRefOid commits(last:1){nodes{commit{statusCheckRollup{state}}}}}}}`

// scheduleRollup 在 delay 之后汇总一次 PR 的 CI；同一 PR 已排队则不重复排。fresh 表示「关联刚建立」：
// 即使库里的 CI 状态没变，也把当前结果当作一次变化交给 onRollup（关联前就已失败的 CI 也要回流）。
func (s *Service) scheduleRollup(repoID, number int64, delay time.Duration, fresh bool) {
	k := pullKey{repoID, number}
	s.mu.Lock()
	if p, ok := s.rollups[k]; ok {
		p.fresh = p.fresh || fresh
		s.mu.Unlock()
		return
	}
	if s.rollups == nil {
		s.rollups = map[pullKey]*pendingRollup{}
	}
	p := &pendingRollup{fresh: fresh}
	s.rollups[k] = p
	s.mu.Unlock()
	run := func() {
		ok := s.enqueue(func(ctx context.Context) {
			s.mu.Lock()
			fresh := p.fresh
			delete(s.rollups, k)
			s.mu.Unlock()
			s.rollup(ctx, repoID, number, fresh)
		})
		if !ok {
			s.mu.Lock()
			delete(s.rollups, k)
			s.mu.Unlock()
			slog.Warn("github: 任务队列已满，跳过 CI 汇总", "repo", repoID, "number", number)
		}
	}
	if delay <= 0 {
		run()
		return
	}
	s.cfg.AfterFunc(delay, run)
}

// onCheckSuite / onStatus：头提交的 CI 有变化，防抖后汇总该提交上打开的、以及检查没跑完就合并或关闭的 PR。
func (s *Service) onCheckSuite(ctx context.Context, _ string, body []byte) (string, error) {
	var ev struct {
		CheckSuite struct {
			HeadSHA string `json:"head_sha"`
		} `json:"check_suite"`
		Repository repoPayload `json:"repository"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return "", err
	}
	return s.rollupHead(ctx, ev.Repository.ID, ev.CheckSuite.HeadSHA)
}

func (s *Service) onStatus(ctx context.Context, _ string, body []byte) (string, error) {
	var ev struct {
		SHA        string      `json:"sha"`
		Repository repoPayload `json:"repository"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return "", err
	}
	return s.rollupHead(ctx, ev.Repository.ID, ev.SHA)
}

func (s *Service) rollupHead(ctx context.Context, repoID int64, sha string) (string, error) {
	s.notifyCICommit(repoID, sha)
	pulls, err := s.st.Q.ListRollupPullsByHead(ctx, db.ListRollupPullsByHeadParams{RepoID: repoID, HeadSha: sha})
	if err != nil {
		return "", err
	}
	if len(pulls) == 0 || sha == "" {
		return "ignored:no_pull", nil
	}
	for _, p := range pulls {
		s.scheduleRollup(repoID, p.Number, rollupDebounce, false)
	}
	return "handled", nil
}

// rollupState 把 GraphQL 的 StatusState 映射成库里的 checks（空串 = 没有汇总）。
func rollupState(v string) string {
	switch v {
	case "SUCCESS":
		return "success"
	case "FAILURE", "ERROR":
		return "failure"
	case "PENDING", "EXPECTED":
		return "pending"
	}
	return ""
}

func strPtr(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

// rollup 用 GraphQL 取 PR 头提交的 CI 汇总并落库；头提交与库里不同时放弃（等后续事件或定时核对）。
func (s *Service) rollup(ctx context.Context, repoID, number int64, fresh bool) {
	if _, err := s.doRollup(ctx, repoID, number, fresh); err != nil && ctx.Err() == nil {
		slog.Warn("github: CI 汇总失败", "repo", repoID, "number", number, "err", err)
	}
}

// pullSlot 选读写 PR 用的槽位：有关联线程时跟随线程，否则按仓库取。
func (s *Service) pullSlot(ctx context.Context, repoID, number int64) (string, error) {
	tgt, _, err := s.pullTarget(ctx, repoID, number)
	if err != nil {
		return "", err
	}
	return s.repoSlot(ctx, repoID, tgt.threadID)
}

// doRollup 见 rollup。stale 表示 GitHub 上 PR 的状态、头提交或草稿标记与库里不同，且已过了 pullEventGrace：对应的事件漏收了，
// 或被旧事件盖掉了（recheckPulls 据此重读 PR）。
func (s *Service) doRollup(ctx context.Context, repoID, number int64, fresh bool) (stale bool, err error) {
	pull, err := s.st.Q.GetGithubPull(ctx, db.GetGithubPullParams{RepoID: repoID, Number: number})
	if err != nil {
		if isNoRows(err) {
			return false, nil
		}
		return false, err
	}
	ok, err := s.admitted(ctx, repoID, number)
	if err != nil || !ok {
		return false, err
	}
	slot, err := s.pullSlot(ctx, repoID, number)
	if err != nil {
		return false, err
	}
	owner, name, _ := strings.Cut(pull.RepoFullName, "/")
	var out struct {
		Repository *struct {
			PullRequest *struct {
				State      string `json:"state"`
				IsDraft    bool   `json:"isDraft"`
				UpdatedAt  string `json:"updatedAt"`
				HeadRefOid string `json:"headRefOid"`
				Commits    struct {
					Nodes []struct {
						Commit struct {
							StatusCheckRollup *struct {
								State string `json:"state"`
							} `json:"statusCheckRollup"`
						} `json:"commit"`
					} `json:"nodes"`
				} `json:"commits"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	if err := s.graphql(ctx, slot, rollupQuery, map[string]any{"owner": owner, "name": name, "number": number}, &out); err != nil {
		return false, err
	}
	if out.Repository == nil || out.Repository.PullRequest == nil {
		return false, nil
	}
	pr := out.Repository.PullRequest
	open := pr.State == "OPEN"
	stale = (strings.ToLower(pr.State) != pull.State || open && (pr.HeadRefOid != pull.HeadSha || pr.IsDraft != pull.Draft)) &&
		s.nowMs()-githubTimeMs(pr.UpdatedAt) >= pullEventGrace.Milliseconds()
	if pr.HeadRefOid != pull.HeadSha {
		return stale, nil
	}
	next := ""
	if n := pr.Commits.Nodes; len(n) > 0 && n[len(n)-1].Commit.StatusCheckRollup != nil {
		next = rollupState(n[len(n)-1].Commit.StatusCheckRollup.State)
	}
	prev := deref(pull.Checks)
	stored := prev != next || deref(pull.ChecksSha) != pull.HeadSha
	// 失败转换要等回流写入 outbox 才算处理完：在此之前 checks_sha 留空，取失败明细出错或进程中断时，
	// 下一次同 sha 汇总仍把它当作转换交给 onRollup；回流与补上 checks_sha 在同一事务里提交。
	pending := open && next == "failure" && (stored || fresh)
	if stored || pending {
		sha := &pull.HeadSha
		if pending {
			sha = nil
		}
		if err := s.st.Q.SetGithubPullChecks(ctx, db.SetGithubPullChecksParams{
			Checks: strPtr(next), ChecksSha: sha, RepoID: repoID, Number: number,
		}); err != nil {
			return false, err
		}
		pull.Checks, pull.ChecksSha = strPtr(next), sha
	}
	if stored {
		live, err := s.st.Q.ListLivePullThreads(ctx, db.ListLivePullThreadsParams{RepoID: repoID, Number: number})
		if err != nil {
			return false, err
		}
		for _, l := range live {
			s.th.Publish(ctx, l.ThreadID)
		}
	}
	if !open {
		return stale, nil // 已合并或关闭：只更新显示，不再把失败回流给线程
	}
	apply, err := s.onRollup(ctx, pull, prev, next, stored || fresh)
	if err != nil || (apply == nil && !pending) {
		return stale, err
	}
	return stale, s.st.Tx(ctx, func(q *db.Queries) error {
		if apply != nil {
			if err := apply(q); err != nil {
				return err
			}
		}
		if !pending {
			return nil
		}
		cur, err := q.GetGithubPull(ctx, db.GetGithubPullParams{RepoID: repoID, Number: number})
		if err != nil || cur.HeadSha != pull.HeadSha {
			return err // 期间头提交已变：UpsertGithubPull 已清掉旧汇总，不再补写
		}
		return q.SetGithubPullChecks(ctx, db.SetGithubPullChecksParams{
			Checks: strPtr(next), ChecksSha: &pull.HeadSha, RepoID: repoID, Number: number,
		})
	})
}

// maxFailedChecks 是一条 CI 回流消息里列出的失败检查上限。
const maxFailedChecks = 10

// failedConclusions 是算作失败的 check run 结论。
var failedConclusions = map[string]bool{
	"failure": true, "timed_out": true, "cancelled": true, "action_required": true, "startup_failure": true,
}

// onRollup 在一次 CI 汇总之后调用：prev / next 是汇总前后的 checks（空串 = 没有），changed 表示库里的值或
// checks_sha 变了、或关联刚建立。CI 转为成功时清零各关联的回流轮数；为失败时把目标线程还不知道的失败检查（不在
// github_seen 里的检查运行）回流到目标线程：转为失败时查一次；一直失败时只在没有待投 CI 行时查，出现新的失败运行
// （另一项检查失败、或重跑后再次失败）才再回流。每个关联最多 maxCIRounds 轮，超出时通知一次并停止。只读库与取明细；
// 要落库的改动以 apply 返回，由 doRollup 在一个事务里执行（nil = 无需写入）。
func (s *Service) onRollup(ctx context.Context, pull db.GithubPull, _, next string, changed bool) (apply func(q *db.Queries) error, err error) {
	if next == "success" {
		return func(q *db.Queries) error {
			return q.ResetGithubPullCIRounds(ctx, db.ResetGithubPullCIRoundsParams{RepoID: pull.RepoID, Number: pull.Number})
		}, nil
	}
	if next != "failure" {
		return nil, nil
	}
	tgt, err := s.st.Q.PullTargetThread(ctx, db.PullTargetThreadParams{RepoID: pull.RepoID, Number: pull.Number})
	if err != nil {
		if isNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	if !tgt.Listening {
		return nil, nil
	}
	if !changed {
		// 一直失败：已有待投的 CI 行时它会在投递前现查，不再另排一行
		n, err := s.st.Q.CountPendingGithubCIOutbox(ctx, db.CountPendingGithubCIOutboxParams{
			ThreadID: tgt.ThreadID, RepoID: pull.RepoID, Number: pull.Number,
		})
		if err != nil || n > 0 {
			return nil, err
		}
	}
	t, err := s.st.Q.GetThread(ctx, tgt.ThreadID)
	if err != nil {
		return nil, err
	}
	// 无项目线程（M15 步骤 3.1）的 CI 回流开关取默认开启
	if t.ProjectID != nil {
		prj, err := s.st.Q.GetProject(ctx, *t.ProjectID)
		if err != nil {
			return nil, err
		}
		if !prj.GithubListenCi {
			return nil, nil
		}
	}
	if tgt.CiRounds > maxCIRounds {
		return nil, nil
	}
	slot, err := s.repoSlot(ctx, pull.RepoID, tgt.ThreadID)
	if err != nil {
		return nil, err
	}
	checks, complete, err := s.failedChecks(ctx, slot, pull.RepoFullName, pull.HeadSha)
	if err != nil {
		return nil, err
	}
	visible := len(checks)
	if checks, err = s.unseenChecks(ctx, tgt.ThreadID, pull.RepoID, pull.Number, checks); err != nil {
		return nil, err
	}
	// 列出的检查里没有失败、列表又被截断：失败在没列出的部分。只在关联刚建立或转为失败时（changed）入队一条（不列检查），
	// 一直失败期间不重复
	truncated := len(checks) == 0 && !complete && visible == 0 && changed
	if len(checks) == 0 && !truncated {
		return nil, nil
	}
	rounds := db.SetThreadPullCIRoundsParams{ThreadID: tgt.ThreadID, RepoID: pull.RepoID, Number: pull.Number}
	if tgt.CiRounds == maxCIRounds {
		if s.n != nil {
			body := s.st.OwnerText(ctx,
				fmt.Sprintf("CI 仍然失败：%s#%d 自动处理了 %d 轮还没通过，不再自动送来这个 PR 的 CI 结果。", pull.RepoFullName, pull.Number, maxCIRounds),
				fmt.Sprintf("CI still failing: %s#%d is still failing after %d automatic rounds; automatic CI delivery stopped for this pull request.",
					pull.RepoFullName, pull.Number, maxCIRounds))
			if err := s.n.PostThread(ctx, tgt.ThreadID, "error", body); err != nil {
				slog.Warn("github: 发送 CI 停止回流通知失败", "thread", tgt.ThreadID, "err", err)
			}
		}
		rounds.CiRounds = maxCIRounds + 1
		return func(q *db.Queries) error { return q.SetThreadPullCIRounds(ctx, rounds) }, nil
	}
	listed, more := capChecks(checks)
	raw, err := json.Marshal(outboxItem{SHA: pull.HeadSha[:min(7, len(pull.HeadSha))], Head: pull.HeadSha, Checks: listed, More: more, Truncated: truncated})
	if err != nil {
		return nil, err
	}
	return func(q *db.Queries) error {
		now := s.nowMs()
		if err := q.InsertGithubOutbox(ctx, db.InsertGithubOutboxParams{
			ID: ids.New("gho"), ThreadID: tgt.ThreadID, RepoID: pull.RepoID, Number: pull.Number, IsPull: true,
			Title: pull.Title, Url: pull.HtmlUrl, Kind: "ci", Item: string(raw), CreatedAt: now, DeliverAfter: now,
		}); err != nil {
			return err
		}
		rounds.CiRounds = tgt.CiRounds + 1
		return q.SetThreadPullCIRounds(ctx, rounds)
	}, nil
}

// capChecks 截到一条消息里列出的上限 maxFailedChecks；more 是没列出的个数（消息里报出，它们不记入已知集合）。
func capChecks(checks []failedCheck) (listed []failedCheck, more int) {
	n := min(len(checks), maxFailedChecks)
	return checks[:n], len(checks) - n
}

// failedChecks 以槽位 slot 的令牌取提交 sha 上失败的 check run（每项检查最近一次运行）与提交状态，全部返回；
// ID 是检查运行的标识（check_run:<id> / status:<id>），重跑是新的一次运行、换 ID。complete 为假表示列表被截断
// （见 commitChecks）：没列出的检查里可能还有失败。
func (s *Service) failedChecks(ctx context.Context, slot, repo, sha string) (out []failedCheck, complete bool, err error) {
	checks, complete, err := s.commitChecks(ctx, slot, repo, sha, nil)
	if err != nil {
		return nil, false, err
	}
	for _, c := range checks {
		if c.failed() {
			out = append(out, failedCheck{ID: c.ID, Name: c.Name, Conclusion: c.Conclusion, URL: c.URL})
		}
	}
	return out, complete, nil
}
