// Package crosscheck 是「做完换人查」：一个线程做完后，由另一个模型在一次性的环境里检查，给出「没问题」或「要改」。
//
// 每一遍检查是一行 thread_checks，由一个协程从头带到尾：开一台检查环境（orbs.check_only，见 internal/orbs/check.go）→
// 放进做的那边此刻的改动 → 在里面开一条隐藏的线程去查 → 等它的结论 → 归档线程、删掉环境。进度都在库里：控制面重启后从
// 停下的那一步接着来。只有读到合格的结论才算查过，其余一律是 failed。
package crosscheck

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 检查的状态（thread_checks.state）。
const (
	StatePreparing = "preparing"
	StateRunning   = "running"
	StatePassed    = "passed"
	StateChanges   = "changes"
	StateFailed    = "failed"
	StateCanceled  = "canceled"
)

// 没查成的原因（thread_checks.reason）。
const (
	ReasonEnv     = "env"
	ReasonAgent   = "agent"
	ReasonQuota   = "quota"
	ReasonTimeout = "timeout"
	ReasonSilent  = "silent"
	ReasonSame    = "same"
)

// 错误码。
const (
	CodeBusy        = "thread_busy"
	CodeRunning     = "check_running"
	CodeUnsupported = "check_unsupported"
	codeSame        = "same_model"
)

const (
	// envLimit 是开一台环境、放好改动的上限（含项目的 setup 脚本）；超过就换一台再试，试满 maxAttempts 次算没开成。
	envLimit    = 10 * time.Minute
	maxAttempts = 2
	// defaultThinking 是没指定时的思考档位。实测 8 件事：高档报得更全一些，但小改动的检查比做它本身还久；中档的花费与耗时
	// 合计约为做事的四分之一。
	defaultThinking = "medium"
	// runLimit 是一遍检查从交出任务到给出结论的上限。
	runLimit = 20 * time.Minute
	// pollEvery 是等结论时复查一次的间隔：正常靠回合结束的通知，它只兜底控制面重启过、漏了通知的。
	pollEvery = 10 * time.Second
	// sweepEvery 是清理残留环境的间隔；刚建的环境可能还没写进检查记录，过了 orphanAge 才算残留。
	sweepEvery = time.Minute
	orphanAge  = 2 * time.Minute
)

// tools 是检查的 agent 能用的工具：能读、能跑命令，没有改文件与派子 agent 的。真正拦住写操作的是环境（orbs.check_only），
// 这张表只是让它别往那边想。
var tools = []string{"read", "find", "grep", "glob", "bash", "lsp", "ast_grep"}

//go:embed rules.md
var rules string

// Threads 是检查用到的线程操作（*threads.Service）。
type Threads interface {
	Create(ctx context.Context, p threads.CreateParams) (apigen.Thread, error)
	Patch(ctx context.Context, id string, p apigen.ThreadPatch) (apigen.Thread, error)
	Delete(ctx context.Context, id string) error
	Deliver(ctx context.Context, threadID string, m threads.AutoMessage, ack func(err error)) (cancel func() bool, err error)
	RecoveredOutcomeMatch(ctx context.Context, threadID, tag string, match func(text string) bool, since int64) (threads.TurnEvent, bool, error)
	MessageBranch(ctx context.Context, id string) (threads.MessageBranch, error)
	BranchModels(ctx context.Context, id string) ([]string, error)
	Publish(ctx context.Context, threadID string)
	SetCheckedBy(threadID, by string)
	RequestUI(ctx context.Context, threadID string, frame json.RawMessage) error
	WithdrawUI(ctx context.Context, threadID, id string) bool
	Busy(ctx context.Context, threadID string) (busy, advising bool, err error)
	DrainCheck(ctx context.Context, threadID string) error
}

// Orbs 是检查用到的环境操作（*orbs.Service）。
type Orbs interface {
	Create(ctx context.Context, p orbs.CreateParams) (db.Orb, error)
	MountLinked(ctx context.Context, orbID string, mounts []orbs.LinkedMount) error
	Delete(ctx context.Context, orbID string) error
	EnsureUsable(ctx context.Context, orbID, feature string, wake bool, wait time.Duration) error
	Do(ctx context.Context, orbID string, req *http.Request) (*http.Response, error)
}

// Service 是换人查的服务。
type Service struct {
	st    *store.Store
	th    Threads
	orbs  Orbs
	now   func() time.Time
	wake  chan struct{}
	limit struct{ env, run, poll, settle time.Duration }
	note  Notifier
	// roles 读现在的角色表；nil 时不提前核对模型。
	roles func() []agentcfg.KnownRole

	// reviewMu 串行化审查的每一步与主人的动作。
	reviewMu sync.Mutex
	// sent 是本进程里已经送出、还没到对话里的退回消息（线程 → Key），由 reviewMu 保护。
	sent map[string]string

	// secrets 见 SetSecrets。
	secrets func(ctx context.Context) (*redact.Redactor, error)

	mu sync.Mutex
	// active 是正在带的检查：收回合结束的通知。
	active map[string]activeCheck
	// moved 见 SetMoved。
	moved func(threadID, question string)
	// watched 是开着审查的线程；holding 是做完还要接着查的；dirty 是有变化、等着核对的。
	watched, holding, dirty map[string]bool
}

type activeCheck struct {
	events chan threads.TurnEvent
	orbID  string // 正在用的环境，收尾期间也不能被 sweep 提前删掉
}

// New 创建服务；Run 之后才开始干活。
func New(st *store.Store, th Threads, o Orbs, note Notifier, roles func() []agentcfg.KnownRole) *Service {
	s := &Service{
		st: st, th: th, orbs: o, note: note, roles: roles, now: time.Now, wake: make(chan struct{}, 1), active: map[string]activeCheck{},
		sent: map[string]string{}, watched: map[string]bool{}, holding: map[string]bool{}, dirty: map[string]bool{},
	}
	s.limit.env, s.limit.run, s.limit.poll, s.limit.settle = envLimit, runLimit, pollEvery, settleFor
	return s
}

// Error 是给调用方看的错误。
type Error struct{ Code, Message string }

func (e *Error) Error() string { return e.Message }

func errf(code, format string, args ...any) error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// StartParams 是开始一遍检查的参数；Role 与 Model 恰好给一个。
type StartParams struct {
	Role, ThinkingLevel, Focus string
	Model                      *apigen.ModelRef
	// RoleAlias 是 Role 指向的另一个 role，只用于显示。
	RoleAlias string
	// Cycle 是第几件事（thread_reviews.cycle）。
	Cycle int64
}

// Start 登记一遍检查并立即返回。
func (s *Service) Start(ctx context.Context, threadID string, p StartParams) (apigen.ThreadCheck, error) {
	p.Role, p.Focus = strings.TrimSpace(p.Role), strings.TrimSpace(p.Focus)
	if (p.Role == "") == (p.Model == nil) {
		return apigen.ThreadCheck{}, errf("invalid", "pass exactly one of role and model")
	}
	if p.ThinkingLevel == "" {
		p.ThinkingLevel = defaultThinking
	}
	row := db.InsertThreadCheckParams{ID: ids.New("chk"), ThreadID: threadID, Role: p.Role, ThinkingLevel: p.ThinkingLevel, Focus: p.Focus, Cycle: p.Cycle, RoleAlias: p.RoleAlias, CreatedAt: s.now().UnixMilli()}
	if p.Model != nil {
		row.Model = p.Model.Provider + "/" + p.Model.ID
	}
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		if _, _, err := source(ctx, q, threadID); err != nil {
			return err
		}
		running, err := q.ListActiveThreadChecks(ctx)
		if err != nil {
			return err
		}
		for _, c := range running {
			if c.ThreadID == threadID {
				return errf(CodeRunning, "this thread is already being checked")
			}
		}
		return q.InsertThreadCheck(ctx, row)
	})
	if err != nil {
		return apigen.ThreadCheck{}, err
	}
	s.kick()
	return s.get(ctx, row.ID)
}

// source 读被查的线程与它的环境，并确认能查：工作线程、停着、环境能取出改动、可信。
func source(ctx context.Context, q *db.Queries, threadID string) (db.Thread, db.Orb, error) {
	t, err := q.GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return t, db.Orb{}, threads.ErrNotFound
	}
	if err != nil {
		return t, db.Orb{}, err
	}
	switch {
	case t.Kind != threads.KindWork || t.Hidden != 0:
		return t, db.Orb{}, errf(CodeUnsupported, "only work threads can be checked")
	case t.OrbID == nil:
		return t, db.Orb{}, errf(CodeUnsupported, "this thread has no environment to take the work from; send it a message to restore it first")
	case t.State != threads.StateIdle:
		return t, db.Orb{}, errf(CodeBusy, "the thread has not finished (it is %s)", t.State)
	}
	o, err := q.GetOrb(ctx, *t.OrbID)
	if err != nil {
		return t, o, err
	}
	switch {
	case orbs.IsRunner(o) || o.Box != 0 || o.Coordinator || o.Computer != 0:
		return t, o, errf(CodeUnsupported, "work on a runner, a box or a computer cannot be checked yet")
	case o.Untrusted || t.Untrusted:
		return t, o, errf(CodeUnsupported, "work of an untrusted thread cannot be checked yet")
	}
	return t, o, nil
}

// List 返回线程的检查，新的在前。
func (s *Service) List(ctx context.Context, threadID string) ([]apigen.ThreadCheck, error) {
	if _, err := s.st.Reader().GetThread(ctx, threadID); errors.Is(err, sql.ErrNoRows) {
		return nil, threads.ErrNotFound
	} else if err != nil {
		return nil, err
	}
	rows, err := s.st.Reader().ListThreadChecks(ctx, threadID)
	if err != nil {
		return nil, err
	}
	out := make([]apigen.ThreadCheck, len(rows))
	for i, c := range rows {
		if out[i], err = s.view(ctx, c); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) get(ctx context.Context, id string) (apigen.ThreadCheck, error) {
	c, err := s.st.Q.GetThreadCheck(ctx, id)
	if err != nil {
		return apigen.ThreadCheck{}, err
	}
	return s.view(ctx, c)
}

func (s *Service) view(ctx context.Context, c db.ThreadCheck) (apigen.ThreadCheck, error) {
	out := apigen.ThreadCheck{
		ID: c.ID, ThreadID: c.ThreadID, State: apigen.ThreadCheckState(c.State), Detail: nonEmpty(c.Detail), Role: nonEmpty(c.Role), RoleAlias: nonEmpty(c.RoleAlias), Cycle: int(c.Cycle), Model: nonEmpty(c.Model),
		Focus: nonEmpty(c.Focus), Head: nonEmpty(c.Head), Snapshot: nonEmpty(c.Snapshot), CheckThreadID: c.CheckThreadID,
		CreatedAt: c.CreatedAt, ReadyAt: c.ReadyAt, FinishedAt: c.FinishedAt,
	}
	if c.Reason != "" {
		out.Reason = new(apigen.ThreadCheckReason(c.Reason))
	}
	if c.Verdict != "" {
		out.Verdict = new(apigen.ThreadCheckVerdict)
		if err := json.Unmarshal([]byte(c.Verdict), out.Verdict); err != nil {
			return out, fmt.Errorf("读取检查 %s 的结论: %w", c.ID, err)
		}
	}
	if c.CheckThreadID != nil {
		u, err := s.st.Reader().ThreadUsageTotals(ctx, *c.CheckThreadID)
		if err != nil {
			return out, err
		}
		out.CostUsd = u.CostUsd
	}
	return out, nil
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// ---- 驱动 ----

func (s *Service) kick() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run 带着所有没结束的检查往前走，直到 ctx 取消；返回前等带检查的协程都停下。
func (s *Service) Run(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	sweep := time.NewTicker(sweepEvery)
	defer sweep.Stop()
	review := time.NewTicker(reviewEvery)
	defer review.Stop()
	s.loadReviews(ctx)
	all := true
	for {
		s.stepAll(ctx, all)
		all = false
		rows, err := s.st.Q.ListActiveThreadChecks(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("读取进行中的检查失败，稍后重试", "err", err)
		}
		for _, c := range rows {
			if ch, ok := s.claim(c.ID); ok {
				wg.Go(func() {
					defer s.release(c.ID)
					s.drive(ctx, c, ch)
				})
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-sweep.C:
			s.sweep(ctx)
		case <-review.C:
			all = true
		}
	}
}

func (s *Service) claim(id string) (<-chan threads.TurnEvent, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.active[id]; ok {
		return nil, false
	}
	// 一遍检查至多两次投递加一次取消
	ch := make(chan threads.TurnEvent, 3)
	s.active[id] = activeCheck{events: ch}
	return ch, true
}

func (s *Service) release(id string) {
	s.mu.Lock()
	delete(s.active, id)
	s.mu.Unlock()
}

func (s *Service) notify(id string, ev threads.TurnEvent) {
	s.mu.Lock()
	ch := s.active[id].events
	s.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- ev:
	default: // 满了也不丢结果：下一次复查从会话记录里读
	}
}

// drive 把一遍检查带到结束，再清掉它的环境。
func (s *Service) drive(ctx context.Context, c db.ThreadCheck, events <-chan threads.TurnEvent) {
	log := slog.With("check", c.ID, "thread", c.ThreadID)
	var end db.FinishThreadCheckParams
	if c.State == StatePreparing {
		var err error
		if c, err = s.open(ctx, c); err != nil {
			if ctx.Err() != nil {
				return // 控制面在退出：下次启动重来
			}
			log.Warn("检查环境没开成", "err", s.hide(ctx, err))
			reason := ReasonEnv
			if e, ok := errors.AsType[*Error](err); ok && e.Code == codeSame {
				reason = ReasonSame
			}
			end = failed(reason, clip(err.Error(), maxTextRunes))
		}
	}
	if end.State == "" && c.State == StateRunning {
		s.mu.Lock()
		a := s.active[c.ID]
		a.orbID = deref(c.OrbID)
		s.active[c.ID] = a
		s.mu.Unlock()
		s.th.SetCheckedBy(c.ThreadID, deref(c.CheckThreadID))
		end = s.await(ctx, c, events)
		s.th.SetCheckedBy(c.ThreadID, "")
		if end.State == "" && ctx.Err() != nil {
			return
		}
	}
	if end.State != "" {
		if err := s.finish(ctx, c.ID, end); err != nil {
			log.Warn("保存检查结果失败，稍后重来", "err", err)
			return
		}
	}
	s.touch(c.ThreadID)
	s.cleanup(ctx, c.ID)
}

func failed(reason, detail string) db.FinishThreadCheckParams {
	return db.FinishThreadCheckParams{State: StateFailed, Reason: reason, Detail: detail}
}

// SetSecrets 设置要遮掉的已知密钥的来源；须在 Run 之前调用。检查环境里有项目的全部密钥，结论、没查成的原因与日志落地前都过一遍。
func (s *Service) SetSecrets(load func(ctx context.Context) (*redact.Redactor, error)) {
	s.secrets = load
}

// redactor 读现在的已知密钥；没设置来源时只按格式遮。
func (s *Service) redactor(ctx context.Context) (*redact.Redactor, error) {
	if s.secrets == nil {
		return redact.New(nil), nil
	}
	r, err := s.secrets(ctx)
	if err != nil {
		return nil, err
	}
	return r.With("secret", nil), nil
}

// hide 遮掉要进日志的错误里的密钥；密钥读不出来时不写原文。
func (s *Service) hide(ctx context.Context, err error) string {
	r, rerr := s.redactor(context.WithoutCancel(ctx))
	if rerr != nil {
		return "(withheld: stored secrets could not be loaded)"
	}
	return r.Text(err.Error())
}

func (s *Service) finish(ctx context.Context, id string, p db.FinishThreadCheckParams) error {
	if r, err := s.redactor(ctx); err != nil {
		// 说不准里面有没有密钥：不能存，也不能当作查过
		if ctx.Err() != nil {
			return ctx.Err()
		}
		p = failed(ReasonAgent, "stored secrets could not be loaded, so the result cannot be shown")
	} else {
		p.Detail = r.Text(p.Detail)
		if p.Verdict != "" {
			v, _ := r.RawJSON(json.RawMessage(p.Verdict))
			p.Verdict = string(v)
		}
	}
	p.ID, p.FinishedAt = id, new(s.now().UnixMilli())
	_, err := s.st.Q.FinishThreadCheck(ctx, p)
	return err
}

// await 等检查的 agent 给出结论。返回的 State 为空表示没有结果要存：控制面在退出，或检查已经被取消。
func (s *Service) await(ctx context.Context, c db.ThreadCheck, events <-chan threads.TurnEvent) db.FinishThreadCheckParams {
	started := c.CreatedAt
	if c.ReadyAt != nil {
		started = *c.ReadyAt
	}
	deadline := time.NewTimer(time.UnixMilli(started).Add(s.limit.run).Sub(s.now()))
	defer deadline.Stop()
	poll := time.NewTicker(s.limit.poll)
	defer poll.Stop()
	asked := c.Asked != 0
	for first := true; ; first = false {
		var ev threads.TurnEvent
		var seen bool
		if !first {
			select {
			case <-ctx.Done():
				return db.FinishThreadCheckParams{}
			case <-deadline.C:
				return failed(ReasonTimeout, "")
			case ev = <-events:
				seen = ev.Tag == turnTag(c.ID, asked) && ev.Status != threads.TurnUnknown
			case <-poll.C:
			}
		}
		if cur, err := s.st.Q.GetThreadCheck(ctx, c.ID); errors.Is(err, sql.ErrNoRows) || (err == nil && cur.State != StateRunning) {
			return db.FinishThreadCheckParams{}
		}
		if c.CheckThreadID == nil {
			return failed(ReasonAgent, "the checking conversation is gone")
		}
		if !seen {
			var err error
			if ev, seen, err = s.th.RecoveredOutcomeMatch(ctx, *c.CheckThreadID, turnTag(c.ID, asked), func(string) bool { return false }, 0); err != nil {
				seen = false
			}
		}
		if !seen {
			if reason, detail, dead := s.dead(ctx, *c.CheckThreadID); dead {
				return failed(reason, detail)
			}
			continue
		}
		if ev.Status != threads.TurnCompleted {
			reason, detail := failure(ev)
			return failed(reason, detail)
		}
		replies := ev.Replies
		if len(replies) == 0 {
			replies = []string{ev.Text}
		}
		v, err := parseVerdict(replies)
		if err == nil {
			state := StateChanges
			if v.Pass {
				state = StatePassed
			}
			b, err := json.Marshal(v)
			if err != nil {
				return failed(ReasonAgent, err.Error())
			}
			if same, err := s.sameModel(ctx, c); err != nil {
				continue // 读不出来就不能算查过：下一次复查再来
			} else if same != "" {
				return failed(ReasonSame, same)
			}
			return db.FinishThreadCheckParams{State: state, Verdict: string(b)}
		}
		if asked {
			return failed(ReasonSilent, clip(replies[len(replies)-1], maxTextRunes))
		}
		// 忘了写结论的催一次；再不写就是没查成
		// 与 dropCheck 串行：读完上一轮后主人可能已经点停，不能再催一句。
		s.reviewMu.Lock()
		n, markErr := s.st.Q.MarkThreadCheckAsked(ctx, c.ID)
		if markErr == nil && n != 0 {
			asked = true
			_, err = s.th.Deliver(ctx, *c.CheckThreadID, threads.AutoMessage{Text: askAgain, Tag: turnTag(c.ID, true)}, nil)
		}
		s.reviewMu.Unlock()
		if asked && err != nil {
			return failed(ReasonSilent, clip(err.Error(), maxTextRunes))
		}
	}
}

const askAgain = "Your last reply has no usable verdict. Do not check anything again. Reply with only the fenced `json` block described in your instructions. If you could not finish checking, say so in plain text instead."

// sameModel 核对这一遍到底是不是换了人：查的对话里实际用过的模型，做的那边也用过就返回它。角色可能是别名，指定的模型不可用时
// agent 会退回别的模型，都只能看实际用的。
func (s *Service) sameModel(ctx context.Context, c db.ThreadCheck) (string, error) {
	did, err := s.th.BranchModels(ctx, c.ThreadID)
	if err != nil {
		return "", err
	}
	checked, err := s.th.BranchModels(ctx, *c.CheckThreadID)
	if err != nil {
		return "", err
	}
	for _, m := range checked {
		if usedModel(did, m) {
			return m, nil
		}
	}
	return "", nil
}

// usedModel 报告 models 里有没有 m：同一个模型可以经不同的服务商用，只比名字的最后一段。
func usedModel(models []string, m string) bool {
	return slices.ContainsFunc(models, func(o string) bool { return strings.EqualFold(path.Base(o), path.Base(m)) })
}

// turnTag 是一遍检查两次投递的标签：第一次交任务，第二次催结论。
func turnTag(checkID string, asked bool) string {
	if asked {
		return checkID + ":ask"
	}
	return checkID
}

// dead 报告检查的线程已经不会再给出结果：agent 没能启动、环境没了。
func (s *Service) dead(ctx context.Context, threadID string) (reason, detail string, dead bool) {
	t, err := s.st.Q.GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return ReasonAgent, "the checking conversation is gone", true
	}
	if err != nil || t.State != threads.StateError {
		return "", "", false
	}
	return ReasonAgent, "the checking agent could not run", true
}

// cleanup 归档检查的对话、删掉它的环境；没做完的由 sweep 接着做。
func (s *Service) cleanup(ctx context.Context, id string) {
	c, err := s.st.Q.GetThreadCheck(ctx, id)
	if err != nil {
		return
	}
	if c.CheckThreadID != nil {
		if c.State == StateCanceled && c.OrbID != nil {
			// 取消已落库，只有带检查的后台协程等：扩展最多等一秒首笔用量，另留一秒给命令和会话复制。
			dctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			err := s.th.DrainCheck(dctx, *c.CheckThreadID)
			cancel()
			if err != nil {
				slog.Warn("检查已停，最后一次用量可能不完整", "check", id, "err", s.hide(ctx, err))
			}
		}
		if _, err := s.th.Patch(ctx, *c.CheckThreadID, apigen.ThreadPatch{Archived: new(true)}); err != nil {
			slog.Warn("归档检查的对话失败", "check", id, "err", err)
		}
	}
	if c.OrbID != nil {
		s.drop(ctx, *c.OrbID)
	}
	if c.State == StateCanceled && c.CheckThreadID != nil {
		s.refreshCost(ctx, c)
	}
}

// drop 删掉一台检查环境，成功后从检查记录里抹掉它。
func (s *Service) drop(ctx context.Context, orbID string) {
	// 控制面退出时也要把删除发出去：删除任务落库，provider 会接着做
	ctx = context.WithoutCancel(ctx)
	if err := s.orbs.Delete(ctx, orbID); err != nil {
		slog.Warn("删除检查环境失败，稍后重试", "orb", orbID, "err", err)
		return
	}
	if err := s.st.Q.ClearThreadCheckOrb(ctx, &orbID); err != nil {
		slog.Warn("清除检查环境的记录失败", "orb", orbID, "err", err)
	}
}

// sweep 清掉没有检查在用的环境与对话：上次没删成的、建好还没记下就重启了的、被查的线程删掉后剩下的。
func (s *Service) sweep(ctx context.Context) {
	stale, err := s.st.Q.ListStaleCheckOrbs(ctx, s.now().Add(-orphanAge).UnixMilli())
	if err != nil {
		slog.Warn("读取残留的检查环境失败", "err", err)
	}
	for _, id := range stale {
		s.mu.Lock()
		inUse := false
		for _, a := range s.active {
			if a.orbID == id {
				inUse = true
				break
			}
		}
		s.mu.Unlock()
		if !inUse {
			s.drop(ctx, id)
		}
	}
	left, err := s.st.Q.ListOrphanCheckThreads(ctx)
	if err != nil {
		slog.Warn("读取残留的检查对话失败", "err", err)
	}
	for _, id := range left {
		if err := s.th.Delete(ctx, id); err != nil {
			slog.Warn("删除残留的检查对话失败", "thread", id, "err", err)
		}
	}
}

// ---- 开环境 ----

// open 开一台检查环境、放好改动、把任务交给检查的 agent，返回 running 的检查。没开成就换一台再试一次。
func (s *Service) open(ctx context.Context, c db.ThreadCheck) (db.ThreadCheck, error) {
	var last error
	for n := c.Attempts; n < maxAttempts; n++ {
		if c.OrbID != nil { // 上一次试到一半的
			s.drop(ctx, *c.OrbID)
		}
		if ok, err := s.st.Q.BeginThreadCheckAttempt(ctx, c.ID); err != nil {
			return c, err
		} else if ok == 0 {
			return s.st.Q.GetThreadCheck(ctx, c.ID) // 已经被取消
		}
		actx, cancel := context.WithTimeout(ctx, s.limit.env)
		last = s.tryOpen(actx, c)
		cancel()
		if ctx.Err() != nil {
			return c, ctx.Err()
		}
		cur, err := s.st.Q.GetThreadCheck(ctx, c.ID)
		if err != nil || cur.State != StatePreparing {
			return cur, err
		}
		c = cur
		var e *Error
		if errors.As(last, &e) {
			break // 换一台也一样
		}
		slog.Warn("检查环境没开成，换一台", "check", c.ID, "attempt", n+1, "err", s.hide(ctx, last))
	}
	if last == nil {
		last = errors.New("the control plane restarted while the environment was starting")
	}
	return c, last
}

func (s *Service) tryOpen(ctx context.Context, c db.ThreadCheck) error {
	t, src, err := source(ctx, s.st.Q, c.ThreadID)
	if err != nil {
		return err
	}
	if c.Model != "" {
		did, err := s.th.BranchModels(ctx, c.ThreadID)
		if err != nil {
			return err
		}
		if usedModel(did, c.Model) {
			return errf(codeSame, "%s", c.Model) // 不用开环境就知道查不了
		}
	}
	mounts, err := s.st.Q.ListOrbRepos(ctx, src.ID)
	if err != nil {
		return err
	}
	env, err := s.orbs.Create(ctx, orbs.CreateParams{
		ProviderID: src.ProviderID, Type: src.Type, ProjectID: deref(src.ProjectID), GithubIdentity: src.GithubIdentity,
		Automation: src.Automation, CheckOnly: true,
	})
	if err != nil {
		return fmt.Errorf("create the environment: %w", err)
	}
	if n, err := s.st.Q.SetThreadCheckOrb(ctx, db.SetThreadCheckOrbParams{ID: c.ID, OrbID: &env.ID}); err != nil || n == 0 {
		s.drop(ctx, env.ID)
		return err
	}
	linked := make([]orbs.LinkedMount, len(mounts))
	for i, m := range mounts {
		linked[i] = orbs.LinkedMount{ProjectID: m.ProjectID, MountName: m.MountName}
	}
	if err := s.orbs.MountLinked(ctx, env.ID, linked); err != nil {
		return fmt.Errorf("mount linked repositories: %w", err)
	}

	// 趁新环境在启动，先把主仓库的改动打包好
	main, err := s.pack(ctx, src.ID, "")
	if err != nil {
		return err
	}
	if err := s.ready(ctx, env.ID, len(mounts) > 0); err != nil {
		return err
	}
	if err := s.move(ctx, src.ID, env.ID, "", main); err != nil {
		return err
	}
	works := []work{main}
	for _, m := range mounts {
		w, err := s.pack(ctx, src.ID, m.MountName)
		if err != nil {
			return err
		}
		if err := s.move(ctx, src.ID, env.ID, m.MountName, w); err != nil {
			return err
		}
		works = append(works, w)
	}

	task, err := s.task(ctx, t, c, works)
	if err != nil {
		return err
	}
	p := threads.CreateParams{
		OrbID: env.ID, ProjectID: deref(t.ProjectID), Prompt: task, Tag: turnTag(c.ID, false), Role: c.Role, ThinkingLevel: c.ThinkingLevel,
		Title: "check " + c.ThreadID, AppendSystemPrompt: rules, AllowedTools: tools, Hidden: true, Muted: true, AutoPrompt: true,
		InitTx: func(ctx context.Context, q *db.Queries, threadID string) error {
			n, err := q.StartThreadCheck(ctx, db.StartThreadCheckParams{
				ID: c.ID, CheckThreadID: &threadID, Head: main.st.Head, Snapshot: main.st.Snapshot, ReadyAt: new(s.now().UnixMilli()),
			})
			if err == nil && n == 0 {
				err = errf(StateCanceled, "the check was canceled")
			}
			return err
		},
	}
	if provider, id, ok := strings.Cut(c.Model, "/"); ok {
		p.Model = &apigen.ModelRef{Provider: provider, ID: id}
	}
	_, err = s.th.Create(ctx, p)
	return err
}

// ready 等环境启动完、setup 跑完：之前仓库还没克隆好，依赖也没装上。
func (s *Service) ready(ctx context.Context, orbID string, linked bool) error {
	if err := s.orbs.EnsureUsable(ctx, orbID, orbs.FeatureSyncApply, true, s.limit.env); err != nil {
		return fmt.Errorf("start the environment: %w", err)
	}
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for {
		o, err := s.st.Q.GetOrb(ctx, orbID)
		if err != nil {
			return err
		}
		pending := int64(0)
		if o.State == orbs.StateReady && linked {
			if pending, err = s.st.Q.CountPendingOrbRepos(ctx, orbID); err != nil {
				return err
			}
		}
		switch {
		case o.State == orbs.StateReady && pending == 0:
			return nil
		case o.State == orbs.StateFailed || o.DeletedAt != nil:
			return errors.New("the environment failed to start")
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("the environment is still %s: %w", o.State, ctx.Err())
		case <-tick.C:
		}
	}
}

// work 是一个仓库里要查的改动。
type work struct {
	mount string
	// base 是改动从哪个提交算起；空 = 没有基线
	base string
	// st 的 Head 为空表示这里没有仓库
	st apigen.OrbSyncState
}

// pack 给做的那边的仓库拍快照，把远端没有的对象打包；不动它的工作区、暂存区与分支。
func (s *Service) pack(ctx context.Context, orbID, mount string) (work, error) {
	w := work{mount: mount}
	q := url.Values{}
	if mount != "" {
		q.Set("mount", mount)
	}
	var git apigen.GitStatus
	if err := s.orbJSON(ctx, orbID, http.MethodGet, "/git/status", q, nil, &git); err != nil {
		return w, fmt.Errorf("read the work: %w", err)
	}
	if !git.Repo || git.Head == nil {
		return w, nil
	}
	req := apigen.OrbSyncPrepareRequest{Force: new(true)}
	if mount != "" {
		req.Mount = &mount
	}
	if git.Base != nil {
		w.base = git.Base.MergeBase
		if strings.HasPrefix(git.Base.Ref, "refs/remotes/") {
			req.Have = []string{w.base} // 远端有的，新环境刚克隆下来也有
		}
	}
	body, err := json.Marshal(req)
	if err != nil {
		return w, err
	}
	if err := s.orbJSON(ctx, orbID, http.MethodPost, "/sync/prepare", nil, strings.NewReader(string(body)), &w.st); err != nil {
		return w, fmt.Errorf("pack the work: %w", err)
	}
	return w, nil
}

// move 把打好包的改动放进检查环境。
func (s *Service) move(ctx context.Context, from, to, mount string, w work) error {
	if w.st.Head == "" {
		return nil
	}
	var bundle io.Reader
	if w.st.Bundle != nil {
		res, err := s.orbDo(ctx, from, http.MethodGet, "/sync/bundle", url.Values{"id": {w.st.Bundle.ID}}, nil)
		if err != nil {
			return fmt.Errorf("copy the work: %w", err)
		}
		defer res.Body.Close()
		bundle = res.Body
	}
	q := url.Values{"head": {w.st.Head}, "snapshot": {w.st.Snapshot}}
	if mount != "" {
		q.Set("mount", mount)
	}
	var out apigen.OrbSyncApplied
	if err := s.orbJSON(ctx, to, http.MethodPost, "/sync/apply", q, bundle, &out); err != nil {
		return fmt.Errorf("copy the work: %w", err)
	}
	return nil
}

func (s *Service) orbDo(ctx context.Context, orbID, method, path string, q url.Values, body io.Reader) (*http.Response, error) {
	feature := orbs.FeatureGit
	if strings.HasPrefix(path, "/sync/") {
		feature = orbs.FeatureSync
	}
	if err := s.orbs.EnsureUsable(ctx, orbID, feature, true, s.limit.env); err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "http", Host: "orbd", Path: path, RawQuery: q.Encode()}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	res, err := s.orbs.Do(ctx, orbID, req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return res, nil
	}
	defer res.Body.Close()
	var e apigen.Error
	if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&e) != nil || e.Message == "" {
		return nil, fmt.Errorf("the environment answered HTTP %d", res.StatusCode)
	}
	return nil, errors.New(e.Message)
}

func (s *Service) orbJSON(ctx context.Context, orbID, method, path string, q url.Values, body io.Reader, out any) error {
	res, err := s.orbDo(ctx, orbID, method, path, q, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(out)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ---- 任务 ----

// 交给检查的 agent 的文字上限（字符）：主人第一句说的是要什么，留得最全；做的人最后的答复次之。
const (
	maxAskRunes    = 8000
	maxFollowRunes = 2000
	maxFollows     = 12
	maxAnswerRunes = 8000
)

// task 写出这次要查什么：主人说过的话、做的人最后的答复、改动在哪。
func (s *Service) task(ctx context.Context, t db.Thread, c db.ThreadCheck, works []work) (string, error) {
	branch, err := s.th.MessageBranch(ctx, t.ID)
	if err != nil {
		return "", err
	}
	var asks []string
	if err := branch.Forward(ctx, func(e transcript.Entry) bool {
		if m, ok := transcript.ParseMessage(e); ok && m.Role == "user" && !m.Synthetic && !ownNotice(m.Text) {
			text := m.Text
			if strings.HasPrefix(text, CheckMessagePrefix) { // 退回去的话里只有主人补的那句是他要的
				_, text, _ = strings.Cut(text, ownerAdds)
			}
			if text = strings.TrimSpace(text); text != "" {
				asks = append(asks, text)
			}
		}
		return true
	}); err != nil {
		return "", err
	}
	answers, err := branch.LastAnswers(ctx, transcript.LastTurn{})
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString("Check this finished work.\n")
	if len(asks) > 0 {
		fmt.Fprintf(&b, "\n<asked>\n%s\n</asked>\n", clip(asks[0], maxAskRunes))
		later := asks[1:]
		if len(later) > maxFollows {
			later = later[len(later)-maxFollows:]
		}
		for _, a := range later {
			fmt.Fprintf(&b, "\n<asked_later>\n%s\n</asked_later>\n", clip(a, maxFollowRunes))
		}
	}
	if texts := transcript.AnswerTexts(answers); len(texts) > 0 {
		fmt.Fprintf(&b, "\n<their_answer>\n%s\n</their_answer>\n", transcript.JoinTexts(texts, maxAnswerRunes))
	}
	before, err := s.foundBefore(ctx, c)
	if err != nil {
		return "", err
	}
	if len(before) > 0 {
		b.WriteString("\nThis work was checked before and sent back. See first whether each of these is really fixed:\n\n<found_before>")
		writeItems(&b, before)
		b.WriteString("</found_before>\n")
	}
	b.WriteByte('\n')
	for _, w := range works {
		where := "the repository in the current directory"
		if w.mount != "" {
			where = "the linked repository ~/workspace/linked/" + w.mount
		}
		switch {
		case w.st.Head == "" && w.mount == "":
			b.WriteString("There is no repository: check the answer itself.\n")
		case w.st.Head == "":
		case w.base == "":
			fmt.Fprintf(&b, "The work is in %s: commits up to %s, plus uncommitted changes shown by `git status`.\n", where, short(w.st.Head))
		case w.base == w.st.Head && !w.st.Dirty:
			if w.mount == "" {
				fmt.Fprintf(&b, "Nothing changed in %s: check the answer itself.\n", where)
			}
		default:
			fmt.Fprintf(&b, "The work is in %s: `git diff %s` plus untracked files in `git status` is everything it changed.\n", where, short(w.base))
		}
	}
	if c.Focus != "" {
		fmt.Fprintf(&b, "\nThe owner wants you to look at this in particular: %s\n", c.Focus)
	}
	r, err := s.redactor(ctx) // 任务正文也会出现在检查过程里
	if err != nil {
		return "", err
	}
	return r.Text(b.String()), nil
}

// foundBefore 是同一件事上一遍列出的问题；第一遍没有。
func (s *Service) foundBefore(ctx context.Context, c db.ThreadCheck) ([]apigen.ThreadCheckItem, error) {
	rows, err := s.st.Q.ListThreadChecks(ctx, c.ThreadID)
	if err != nil {
		return nil, err
	}
	for _, p := range rows { // 新的在前
		if p.ID == c.ID || p.Cycle != c.Cycle || p.CreatedAt > c.CreatedAt || p.State != StateChanges {
			continue
		}
		var v apigen.ThreadCheckVerdict
		if err := json.Unmarshal([]byte(p.Verdict), &v); err != nil {
			return nil, fmt.Errorf("读取检查 %s 的结论: %w", p.ID, err)
		}
		return v.Items, nil
	}
	return nil, nil
}

func short(sha string) string { return sha[:min(12, len(sha))] }

// ---- threads.Observer ----

// TurnEnded 收检查的 agent 一轮的结局。持线程锁调用，只入队。
func (s *Service) TurnEnded(ev threads.TurnEvent) {
	if id, _, _ := strings.Cut(ev.Tag, ":"); strings.HasPrefix(id, "chk_") {
		s.notify(id, ev)
	}
}

// StateChanged、EntriesAppended 让开着审查的线程尽快核对一遍。
func (s *Service) StateChanged(ev threads.StateEvent) { s.touchWatched(ev.ThreadID) }
func (s *Service) InputRequested(threads.InputEvent)  {}
func (s *Service) InputResolved(string, string)       {}
func (s *Service) Seen(string)                        {}
func (s *Service) EntriesAppended(threadID string)    { s.touchWatched(threadID) }

// AdvisorsSettled 实现 threads.AdvisorObserver：顾问都表态了，可以查了。
func (s *Service) AdvisorsSettled(threadID string) { s.touchWatched(threadID) }
