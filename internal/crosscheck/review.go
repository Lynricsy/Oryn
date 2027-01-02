package crosscheck

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 一条线程「做完换人查」走到哪一步（thread_reviews.state）。顺序由这里推进，不靠任何 agent 记得：
//
//	working → checking → passed
//	             ├→ fixing → checking …（至多退回 maxBacks 次）
//	             └→ asking（退回够次数了、没查成；做的那边断了也到这里）→ 主人定
//
// 推进只看库里的事实：线程停没停、进入这一步之后对话里多了什么、检查有没有结论。控制面重启后照同样的事实接着走。
const (
	ReviewIdle     = "idle"
	ReviewWorking  = "working"
	ReviewChecking = "checking"
	ReviewFixing   = "fixing"
	ReviewAsking   = "asking"
	ReviewPassed   = "passed"
	ReviewAccepted = "accepted"
	ReviewSkipped  = "skipped"
	ReviewStopped  = "stopped"
)

// asking 的缘由，没查成的另见 Reason*。
const (
	reasonRounds      = "rounds"
	reasonBroke       = "broke"
	reasonUnsupported = "unsupported"
)

// 一段做或改怎么结束的（work.How）。
const (
	workDone    = "done"
	workBroke   = "broke"
	workStopped = "stopped"
)

const (
	// maxBacks 是一件事自动退回去改的次数；之后要主人点头才再改。
	maxBacks = 2
	// settleFor 是线程停下多久才算做完：排着的消息、后台子 agent 的回报会让它马上又动起来。
	settleFor = 2 * time.Second
	// advisorWait 是等顾问表态的上限，与完成通知相同。
	advisorWait = 90 * time.Second
	// reviewEvery 是没有事件时也核对一遍的间隔，兜底漏掉的通知。
	reviewEvery = 30 * time.Second
	// ownerAdds 引出退回消息里主人补的话。
	ownerAdds = "\nThe owner adds:\n"
	// CheckMessagePrefix 是退回去的消息的开头；界面据此画成退回的卡片。
	CheckMessagePrefix = "[Oryn check "
	// BackTagPrefix 是退回去的消息的投递标签前缀。
	BackTagPrefix = "review_"
	// CodeStep 是现在这一步做不了这个动作。
	CodeStep = "review_step"
)

// Notifier 是审查要告诉主人的事（notify.Service）。
type Notifier interface {
	// ReviewDone 在查过、没有要主人定的事时调用：做完那一刻压下的完成通知现在发。
	ReviewDone(threadID string)
}

// stretch 是一段做或改。
type stretch struct {
	At    int64  `json:"at"`
	End   int64  `json:"end,omitempty"`
	Model string `json:"model,omitempty"`
	Role  string `json:"role,omitempty"`
	Alias string `json:"alias,omitempty"`
	How   string `json:"how,omitempty"`
}

// Holding 报告线程做完是不是还要接着查（完成通知因此先压着）。持锁调用，O(1)。
func (s *Service) Holding(threadID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.holding[threadID]
}

// ReviewTx 在建线程的事务里给新线程打开「做完换人查」。
func (s *Service) ReviewTx(ctx context.Context, q *db.Queries, threadID string, in apigen.ThreadReviewSettings) error {
	r := db.ThreadReview{ThreadID: threadID, State: ReviewIdle, Works: "[]", Allowed: maxBacks}
	if err := s.configure(&r, in.Role, in.Model, in.ThinkingLevel, in.Focus); err != nil {
		return err
	}
	if r.Enabled = in.Enabled; r.Enabled {
		s.newCycle(&r)
	}
	return q.SaveThreadReview(ctx, db.SaveThreadReviewParams(r))
}

// configure 改由谁查、重点查什么；省略的沿用原来的。
func (s *Service) configure(r *db.ThreadReview, role *string, model *apigen.ModelRef, level, focus *string) error {
	name := strings.TrimSpace(deref(role))
	switch {
	case name != "" && model != nil:
		return errf("invalid", "pass role or model, not both")
	case name != "":
		r.Role, r.RoleAlias, r.Model, r.ThinkingLevel = name, s.aliasOf(name), "", ""
	case model != nil:
		r.Role, r.RoleAlias, r.Model, r.ThinkingLevel = "", "", model.Provider+"/"+model.ID, ""
	case r.Role == "" && r.Model == "":
		return errf("invalid", "say who checks: role or model")
	}
	if level != nil {
		r.ThinkingLevel = *level
	}
	if focus != nil {
		r.Focus = strings.TrimSpace(*focus)
	}
	return nil
}

// Created 在带审查的线程建好之后调用（ReviewTx 提交之后）。
func (s *Service) Created(ctx context.Context, threadID string) {
	if r, err := s.st.Q.GetThreadReview(ctx, threadID); err == nil {
		s.hold(r)
	}
	s.touch(threadID)
}

// Review 返回线程的审查与这件事的每一步。
func (s *Service) Review(ctx context.Context, threadID string) (apigen.ThreadReviewDetail, error) {
	out := apigen.ThreadReviewDetail{Steps: []apigen.ThreadReviewStep{}}
	q := s.st.Reader()
	if _, err := q.GetThread(ctx, threadID); errors.Is(err, sql.ErrNoRows) {
		return out, threads.ErrNotFound
	} else if err != nil {
		return out, err
	}
	r, err := q.GetThreadReview(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	} else if err != nil {
		return out, err
	}
	out.Review = new(threads.ReviewAPI(r))
	works := decodeWorks(r.Works)
	rows, err := q.ListThreadChecks(ctx, threadID)
	if err != nil {
		return out, err
	}
	var checks []apigen.ThreadCheck
	for _, c := range rows {
		if c.Cycle != r.Cycle {
			continue
		}
		v, err := s.view(ctx, c)
		if err != nil {
			return out, err
		}
		checks = append(checks, v)
	}
	// 两边都按时间排好了（检查是新的在前），归并成一串
	for i := 0; i < len(works) || len(checks) > 0; {
		if n := len(checks); n > 0 && (i == len(works) || checks[n-1].CreatedAt < works[i].At) {
			c := checks[n-1]
			checks = checks[:n-1]
			out.Steps = append(out.Steps, apigen.ThreadReviewStep{Kind: apigen.ReviewStepCheck, At: c.CreatedAt, End: c.FinishedAt, CostUsd: c.CostUsd, Check: &c})
			continue
		}
		w := works[i]
		i++
		step := apigen.ThreadReviewStep{Kind: apigen.ReviewStepWork, At: w.At, Model: nonEmpty(w.Model), Role: nonEmpty(w.Role), RoleAlias: nonEmpty(w.Alias)}
		to := s.now().UnixMilli() + 1
		if w.End != 0 {
			step.End, to = &w.End, w.End
		}
		if w.How != "" {
			step.How = new(apigen.ThreadReviewStepHow(w.How))
		}
		if step.CostUsd, err = q.SumThreadCostBetween(ctx, db.SumThreadCostBetweenParams{ThreadID: &threadID, FromTs: w.At, ToTs: to}); err != nil {
			return out, err
		}
		out.Steps = append(out.Steps, step)
	}
	return out, nil
}

// SetReview 开关审查，或改由谁查。
func (s *Service) SetReview(ctx context.Context, threadID string, in apigen.ThreadReviewSettings) (apigen.ThreadReview, error) {
	return s.change(ctx, threadID, func(t db.Thread, r *db.ThreadReview) error {
		if err := s.configure(r, in.Role, in.Model, in.ThinkingLevel, in.Focus); err != nil {
			return err
		}
		was := r.Enabled
		r.Enabled = in.Enabled
		rests := t.State == threads.StateIdle || t.State == threads.StateError
		if !r.Enabled || was || rests || r.State == ReviewChecking || r.State == ReviewFixing {
			if r.Enabled && !was && !active(r.State) { // 停着时打开：从下一件事开始
				var err error
				r.Mark, err = s.tail(ctx, threadID)
				return err
			}
			return nil
		}
		// 正在做的时候打开：从主人上一句话算起，那之后的答复就是要查的
		mark, err := s.lastAsk(ctx, threadID)
		if err != nil {
			return err
		}
		s.newCycle(r)
		r.Mark = mark
		works := decodeWorks(r.Works) // 已经做了一会儿了
		works[0].At = min(works[0].At, t.StateChangedAt)
		b, _ := json.Marshal(works)
		r.Works = string(b)
		return nil
	})
}

// Act 是主人的一个动作。
func (s *Service) Act(ctx context.Context, threadID string, in apigen.ThreadReviewActionRequest) (apigen.ThreadReview, error) {
	return s.change(ctx, threadID, func(t db.Thread, r *db.ThreadReview) error {
		wrong := errf(CodeStep, "not possible while the review is %s", r.State)
		switch in.Action {
		case apigen.ReviewCheck:
			if r.State == ReviewChecking {
				return errf(CodeRunning, "this thread is already being checked")
			}
			if err := s.configure(r, in.Role, in.Model, in.ThinkingLevel, in.Text); err != nil {
				return err
			}
			s.withdraw(ctx, *r) // 有提问卡时线程算在等主人，开不了检查
			if _, _, err := source(ctx, s.st.Q, threadID); err != nil {
				return err
			}
			r.Enabled = true
			if r.State != ReviewAsking || r.Reason == reasonRounds || r.Reason == reasonBroke {
				s.newCycle(r)
				r.Works = "[]"
			}
			mark, err := s.tail(ctx, threadID)
			if err != nil {
				return err
			}
			return s.check(ctx, r, mark)
		case apigen.ReviewAgain:
			if r.State != ReviewAsking || r.Reason != reasonRounds {
				return wrong
			}
			if t.State != threads.StateIdle {
				return errf(CodeBusy, "the thread has not finished (it is %s)", t.State)
			}
			r.Allowed = r.Backs + 1
			mark, err := s.tail(ctx, threadID)
			if err != nil {
				return err
			}
			return s.sendBack(ctx, r, mark, strings.TrimSpace(deref(in.Text)))
		case apigen.ReviewAccept:
			if r.State != ReviewAsking {
				return wrong
			}
			s.enter(r, ReviewAccepted, "", "")
		case apigen.ReviewSkip:
			switch r.State {
			case ReviewWorking, ReviewFixing:
				r.Enabled = false // 做完就停
			case ReviewChecking, ReviewAsking:
				if err := s.dropCheck(ctx, threadID); err != nil {
					return err
				}
				s.enter(r, ReviewSkipped, "", "")
			default:
				return wrong
			}
		case apigen.ReviewStop:
			if r.State != ReviewChecking {
				return wrong
			}
			if err := s.dropCheck(ctx, threadID); err != nil {
				return err
			}
			s.enter(r, ReviewStopped, "", "")
		default:
			return errf("invalid", "unknown action %q", in.Action)
		}
		return nil
	})
}

// change 在锁里改一条线程的审查并保存；没有时从空的开始。
func (s *Service) change(ctx context.Context, threadID string, fn func(t db.Thread, r *db.ThreadReview) error) (apigen.ThreadReview, error) {
	s.reviewMu.Lock()
	defer s.reviewMu.Unlock()
	t, err := s.st.Q.GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return apigen.ThreadReview{}, threads.ErrNotFound
	}
	if err != nil {
		return apigen.ThreadReview{}, err
	}
	if t.Kind != threads.KindWork || t.Hidden != 0 {
		return apigen.ThreadReview{}, errf(CodeUnsupported, "only work threads can be checked")
	}
	r, err := s.st.Q.GetThreadReview(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		r, err = db.ThreadReview{ThreadID: threadID, State: ReviewIdle, Works: "[]", Allowed: maxBacks, ChangedAt: s.now().UnixMilli()}, nil
	}
	if err != nil {
		return apigen.ThreadReview{}, err
	}
	was := r
	if t.State == threads.StateAwaitingInput && r.State == ReviewAsking { // 只因那张提问卡在等：agent 是停着的
		t.State = threads.StateIdle
	}
	if err := fn(t, &r); err != nil {
		return apigen.ThreadReview{}, errors.Join(err, s.ask(ctx, was)) // 动作没成：卡还要在
	}
	if err := s.save(ctx, was, r); err != nil {
		return apigen.ThreadReview{}, err
	}
	s.touch(threadID)
	return threads.ReviewAPI(r), nil
}

// save 写库、更新「先压着完成通知」的名单、推送线程，并把等主人定的事登记给通知。调用方持有 reviewMu。
func (s *Service) save(ctx context.Context, was, r db.ThreadReview) error {
	if was == r {
		return nil
	}
	if err := s.st.Q.SaveThreadReview(ctx, db.SaveThreadReviewParams(r)); err != nil {
		return err
	}
	s.hold(r)
	s.th.Publish(ctx, r.ThreadID)
	if was.State != r.State || was.ChangedAt != r.ChangedAt {
		s.withdraw(ctx, was)
		if err := s.ask(ctx, r); err != nil {
			return err
		}
	}
	if s.note != nil && was.State != r.State && r.State == ReviewPassed {
		s.note.ReviewDone(r.ThreadID)
	}
	if s.moved != nil && was.State != r.State && !active(r.State) {
		if r.State != ReviewAsking {
			s.moved(r.ThreadID, "")
		} else if r.Reason != reasonBroke { // 做的那边断了：线程出错自己会报
			s.moved(r.ThreadID, s.askTitle(ctx, r, 0))
		}
	}
	return nil
}

// SetMoved 设置审查停下来等主人（question 是要定的事）或结束（question 为空）时要告诉谁；须在服务对外可用之前调用。
func (s *Service) SetMoved(f func(threadID, question string)) { s.moved = f }

// 提问卡上的选项。应答只带选中的文字，两种语言都认。
var choices = map[apigen.ThreadReviewActionRequestAction][2]string{
	apigen.ReviewAgain:  {"再改一次", "Fix once more"},
	apigen.ReviewAccept: {"就这样收下", "Accept as is"},
	apigen.ReviewCheck:  {"再查一次", "Check again"},
	apigen.ReviewSkip:   {"不查了", "Don’t check"},
}

func cardID(r db.ThreadReview) string {
	return fmt.Sprintf("%s%d", threads.ReviewUIPrefix, r.ChangedAt)
}

// ask 在线程里挂出等主人定的提问卡（重复调用幂等）。做的那边断了的不挂：线程自己有出错提示和「继续」。
func (s *Service) ask(ctx context.Context, r db.ThreadReview) error {
	if r.State != ReviewAsking || r.Reason == reasonBroke {
		return nil
	}
	lang := 0
	if v, err := s.st.Reader().GetOwnerLanguage(ctx); err == nil && v == string(apigen.En) {
		lang = 1
	}
	can := []apigen.ThreadReviewActionRequestAction{apigen.ReviewAgain, apigen.ReviewAccept}
	switch r.Reason {
	case reasonRounds:
	case ReasonSame, reasonUnsupported: // 原样再查还是一样
		can = []apigen.ThreadReviewActionRequestAction{apigen.ReviewSkip}
	default:
		can = []apigen.ThreadReviewActionRequestAction{apigen.ReviewCheck, apigen.ReviewSkip}
	}
	options := make([]map[string]string, len(can))
	for i, c := range can {
		options[i] = map[string]string{"label": choices[c][lang]}
	}
	frame, err := json.Marshal(map[string]any{
		"type": "extension_ui_request", "id": cardID(r), "method": "ask",
		"questions": []any{map[string]any{"id": "review", "question": s.askTitle(ctx, r, lang), "options": options}},
		"oryn":      map[string]string{"action": "review", "reason": r.Reason},
	})
	if err != nil {
		return err
	}
	return s.th.RequestUI(ctx, r.ThreadID, frame)
}

func (s *Service) withdraw(ctx context.Context, r db.ThreadReview) {
	if r.State == ReviewAsking {
		s.th.WithdrawUI(ctx, r.ThreadID, cardID(r))
	}
}

// Answered 收主人在提问卡上的应答。自己写了话的按「照这句再改」，没查成时则是照这句再查；关掉卡等于收下、不查了。
func (s *Service) Answered(ctx context.Context, threadID string, resp json.RawMessage) {
	var a struct {
		Answers []struct {
			SelectedOptions []string `json:"selectedOptions"`
			CustomInput     string   `json:"customInput"`
		} `json:"answers"`
	}
	r, err := s.st.Q.GetThreadReview(ctx, threadID)
	if err == nil {
		err = json.Unmarshal(resp, &a)
	}
	if err != nil {
		slog.Warn("读取审查提问的应答失败", "thread", threadID, "err", err)
		return
	}
	rounds := r.Reason == reasonRounds
	in := apigen.ThreadReviewActionRequest{Action: apigen.ReviewSkip}
	if rounds {
		in.Action = apigen.ReviewAccept
	}
	if len(a.Answers) > 0 {
		for action, labels := range choices {
			if slices.Contains(a.Answers[0].SelectedOptions, labels[0]) || slices.Contains(a.Answers[0].SelectedOptions, labels[1]) {
				in.Action = action
			}
		}
		if text := strings.TrimSpace(a.Answers[0].CustomInput); text != "" {
			in.Action, in.Text = apigen.ReviewCheck, &text
			if rounds {
				in.Action = apigen.ReviewAgain
			}
		}
	}
	if _, err := s.Act(ctx, threadID, in); err != nil {
		slog.Warn("审查提问的应答没能执行", "thread", threadID, "action", in.Action, "err", err)
	}
}

func (s *Service) hold(r db.ThreadReview) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watched[r.ThreadID] = r.Enabled || active(r.State) || r.State == ReviewAsking
	s.holding[r.ThreadID] = r.Enabled || r.State == ReviewChecking
}

// active 报告这件事还在走，不用等主人。
func active(state string) bool {
	return state == ReviewWorking || state == ReviewChecking || state == ReviewFixing
}

// enter 进入一步，收好上一段做或改、开始新的一段。
func (s *Service) enter(r *db.ThreadReview, state, reason, detail string) {
	now := s.now().UnixMilli()
	works := decodeWorks(r.Works)
	if n := len(works); n > 0 && works[n-1].End == 0 {
		works[n-1].End = now
	}
	if state == ReviewWorking || state == ReviewFixing {
		works = append(works, stretch{At: now})
	}
	b, _ := json.Marshal(works)
	r.Works, r.State, r.Reason, r.Detail, r.ChangedAt = string(b), state, reason, detail, now
}

// newCycle 开始一件新的事：次数从头算。
func (s *Service) newCycle(r *db.ThreadReview) {
	r.Cycle++
	r.Backs, r.Allowed, r.Items, r.Works = 0, maxBacks, 0, "[]"
	s.enter(r, ReviewWorking, "", "")
}

func decodeWorks(raw string) []stretch {
	var out []stretch
	_ = json.Unmarshal([]byte(raw), &out) // 只有这里写它
	return out
}

// closeWork 记下刚结束的那一段是谁做的、怎么结束的。
func closeWork(r *db.ThreadReview, t db.Thread, model, how string) {
	works := decodeWorks(r.Works)
	if n := len(works); n > 0 && works[n-1].End == 0 {
		w := &works[n-1]
		w.End, w.Model, w.Role, w.Alias, w.How = t.StateChangedAt, model, deref(t.ModelRole), deref(t.ModelRoleAlias), how
		b, _ := json.Marshal(works)
		r.Works = string(b)
	}
}

// ---- 推进 ----

// touch 让一条线程的审查尽快核对一遍。任意 goroutine、持线程锁都可调用。
func (s *Service) touch(threadID string) {
	s.mu.Lock()
	s.dirty[threadID] = true
	s.mu.Unlock()
	s.kick()
}

// touchWatched 同 touch，只理会开着审查的线程：每条线程的每次变化都会走到这里。
func (s *Service) touchWatched(threadID string) {
	s.mu.Lock()
	ok := s.watched[threadID]
	s.mu.Unlock()
	if ok {
		s.touch(threadID)
	}
}

// loadReviews 在启动时记下开着审查的线程，并重新登记等主人定的事（通知只在内存里）。
func (s *Service) loadReviews(ctx context.Context) {
	rows, err := s.st.Q.ListThreadReviews(ctx)
	if err != nil {
		slog.Warn("读取审查失败", "err", err)
		return
	}
	for _, r := range rows {
		s.hold(r)
		if active(r.State) {
			s.touch(r.ThreadID)
		}
		if err := s.ask(ctx, r); err != nil {
			slog.Warn("挂出审查提问失败", "thread", r.ThreadID, "err", err)
		}
	}
}

// stepAll 核对有变化的审查；all 为真时核对全部还在走的。
func (s *Service) stepAll(ctx context.Context, all bool) {
	s.mu.Lock()
	todo := s.dirty
	s.dirty = map[string]bool{}
	if all {
		for id, ok := range s.watched {
			if ok {
				todo[id] = true
			}
		}
	}
	s.mu.Unlock()
	for id := range todo {
		if ctx.Err() != nil {
			return
		}
		if err := s.step(ctx, id); err != nil && ctx.Err() == nil {
			slog.Warn("审查没能往下走，稍后再试", "thread", id, "err", err)
		}
	}
}

func (s *Service) step(ctx context.Context, threadID string) error {
	s.reviewMu.Lock()
	defer s.reviewMu.Unlock()
	r, err := s.st.Q.GetThreadReview(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		s.mu.Lock()
		delete(s.watched, threadID)
		delete(s.holding, threadID)
		s.mu.Unlock()
		return nil
	}
	if err != nil {
		return err
	}
	was := r
	if err := s.advance(ctx, &r); err != nil {
		return err
	}
	if r.State != was.State { // 几个事件会并成一次核对：下一步的事可能也已经发生了
		s.touch(threadID)
	}
	return s.save(ctx, was, r)
}

func (s *Service) advance(ctx context.Context, r *db.ThreadReview) error {
	t, err := s.st.Q.GetThread(ctx, r.ThreadID)
	if err != nil {
		return err
	}
	if t.ArchivedAt != nil {
		if active(r.State) || r.State == ReviewAsking {
			if err := s.dropCheck(ctx, r.ThreadID); err != nil {
				return err
			}
			s.enter(r, ReviewStopped, "", "")
		}
		return nil
	}
	if r.State == ReviewWorking || r.State == ReviewFixing {
		return s.advanceWork(ctx, r, t)
	}
	now, err := s.since(ctx, r.ThreadID, r.Mark)
	if err != nil {
		return err
	}
	switch r.State {
	case ReviewChecking:
		return s.advanceCheck(ctx, r, t, now)
	case ReviewAsking:
		if now.spoke {
			rounds := r.Reason == reasonRounds
			backs, allowed, items := r.Backs, r.Backs+1, r.Items
			if !rounds {
				backs, allowed = 0, maxBacks
			}
			s.enter(r, ReviewWorking, "", "")
			r.Backs, r.Allowed, r.Items = backs, allowed, items
		} else if r.Reason == reasonBroke && t.State == threads.StateWorking { // 主人点了继续
			s.enter(r, ReviewWorking, "", "")
		}
	default:
		if r.Enabled && now.spoke {
			mark := r.Mark
			s.newCycle(r)
			r.Mark = mark
		}
	}
	return nil
}

// advanceWork：做或改的那一轮停稳了没有，停在什么上。
func (s *Service) advanceWork(ctx context.Context, r *db.ThreadReview, t db.Thread) error {
	rested, err := s.rested(ctx, t)
	if err != nil || !rested {
		return err
	}
	// 自动接续期间会暂时空闲或报错。等登记结束再读对话，避免拿恢复前的失败当成最终结果。
	recovery, err := s.st.Reader().GetThreadRecovery(ctx, r.ThreadID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if recovery.DueAt != nil {
		return nil
	}
	now, err := s.since(ctx, r.ThreadID, r.Mark)
	if err != nil {
		return err
	}
	switch {
	case recovery.Phase == string(apigen.RecoveryStopped) || t.State == threads.StateError || now.how == workBroke:
		closeWork(r, t, now.model, workBroke)
		s.enter(r, ReviewAsking, reasonBroke, recovery.Reason)
		r.Mark = now.tail
	case now.how == workStopped:
		closeWork(r, t, now.model, workStopped)
		s.enter(r, ReviewStopped, "", "")
		r.Mark = now.tail
	case r.State == ReviewFixing && !now.sent && !now.spoke:
		// 自动接续答完的仍是上一轮。退回还没到、主人也没接手，重启后仍按原 Key 补送。
		return s.deliverBack(ctx, r)
	case now.how == workDone:
		closeWork(r, t, now.model, workDone)
		if !r.Enabled {
			s.enter(r, ReviewSkipped, "", "")
			r.Mark = now.tail
			return nil
		}
		return s.check(ctx, r, now.tail)
	}
	return nil
}

func (s *Service) advanceCheck(ctx context.Context, r *db.ThreadReview, t db.Thread, now progress) error {
	if now.rewound { // 主人撤回了对话：这一遍查的已经不是现在的样子，要查再点
		if err := s.dropCheck(ctx, r.ThreadID); err != nil {
			return err
		}
		s.enter(r, ReviewStopped, "", "")
		r.Mark = now.tail
		return nil
	}
	if now.spoke || t.State == threads.StateWorking { // 又动起来了：作废，做完从头查
		if err := s.dropCheck(ctx, r.ThreadID); err != nil {
			return err
		}
		// 状态常比那句话先到，这时还不知道是谁带起的，一律从头算
		r.Backs, r.Allowed, r.Items = 0, maxBacks, 0
		s.enter(r, ReviewWorking, "", "")
		return nil
	}
	c, err := s.latest(ctx, r.ThreadID)
	if err != nil {
		return err
	}
	switch c.State {
	case StatePreparing, StateRunning:
		return nil
	case StatePassed:
		r.Items = 0
		s.enter(r, ReviewPassed, "", "")
	case StateChanges:
		var v apigen.ThreadCheckVerdict
		if err := json.Unmarshal([]byte(c.Verdict), &v); err != nil {
			return fmt.Errorf("读取检查 %s 的结论: %w", c.ID, err)
		}
		r.Items = int64(len(v.Items))
		if r.Backs < r.Allowed {
			return s.sendBack(ctx, r, now.tail, "")
		}
		s.enter(r, ReviewAsking, reasonRounds, "")
	case StateCanceled:
		s.enter(r, ReviewStopped, "", "")
	default:
		s.enter(r, ReviewAsking, c.Reason, c.Detail)
	}
	r.Mark = now.tail
	return nil
}

// check 开始查一遍；查不了就停下来问主人。
func (s *Service) check(ctx context.Context, r *db.ThreadReview, mark int64) error {
	r.Mark = mark
	p := StartParams{Role: r.Role, RoleAlias: r.RoleAlias, ThinkingLevel: r.ThinkingLevel, Focus: r.Focus, Cycle: r.Cycle}
	if provider, id, ok := strings.Cut(r.Model, "/"); ok {
		p.Model = &apigen.ModelRef{Provider: provider, ID: id}
	}
	if m := s.roleModel(r.Role); m != "" {
		did, err := s.th.BranchModels(ctx, r.ThreadID)
		if err != nil {
			return err
		}
		if usedModel(did, m) { // 角色在设置里改了模型，或本来就是同一个：不白查一遍
			s.enter(r, ReviewAsking, ReasonSame, m)
			return nil
		}
	}
	_, err := s.Start(ctx, r.ThreadID, p)
	if e, ok := errors.AsType[*Error](err); ok && e.Code != CodeBusy && e.Code != CodeRunning {
		s.enter(r, ReviewAsking, reasonUnsupported, e.Message)
		return nil
	}
	if err != nil {
		return err
	}
	s.enter(r, ReviewChecking, "", "")
	return nil
}

// dropCheck 停下正在查的那一遍（没有就什么都不做）；它的环境由带它的协程删。
func (s *Service) dropCheck(ctx context.Context, threadID string) error {
	c, err := s.latest(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if c.State != StatePreparing && c.State != StateRunning {
		return nil
	}
	if err := s.finish(ctx, c.ID, db.FinishThreadCheckParams{State: StateCanceled}); err != nil {
		return err
	}
	s.notify(c.ID, threads.TurnEvent{})
	return nil
}

// refreshCost 让已经打开的审查面板重读停止后的花费。不能动下一件事或又开始的检查。
func (s *Service) refreshCost(ctx context.Context, c db.ThreadCheck) {
	s.reviewMu.Lock()
	defer s.reviewMu.Unlock()
	r, err := s.st.Q.GetThreadReview(ctx, c.ThreadID)
	if err != nil || r.Cycle != c.Cycle || (r.State != ReviewStopped && r.State != ReviewSkipped) {
		return
	}
	was := r
	r.ChangedAt = max(r.ChangedAt+1, s.now().UnixMilli())
	if err := s.save(ctx, was, r); err != nil {
		slog.Warn("刷新检查花费失败", "check", c.ID, "err", err)
	}
}

func (s *Service) latest(ctx context.Context, threadID string) (db.ThreadCheck, error) {
	rows, err := s.st.Q.ListThreadChecks(ctx, threadID)
	if err != nil {
		return db.ThreadCheck{}, err
	}
	if len(rows) == 0 {
		return db.ThreadCheck{}, sql.ErrNoRows
	}
	return rows[0], nil
}

// sendBack 把最近一遍列出的问题退回给做的那边；say 是主人补的话。
func (s *Service) sendBack(ctx context.Context, r *db.ThreadReview, mark int64, say string) error {
	r.Mark = mark
	r.Backs++
	s.enter(r, ReviewFixing, "", say)
	was := *r
	was.State = ReviewChecking
	if err := s.save(ctx, was, *r); err != nil { // 先记下走到哪，再送出去：中途退出时照着补送
		return err
	}
	return s.deliverBack(ctx, r)
}

func (s *Service) deliverBack(ctx context.Context, r *db.ThreadReview) error {
	c, err := s.latest(ctx, r.ThreadID)
	if err != nil {
		return err
	}
	var v apigen.ThreadCheckVerdict
	if err := json.Unmarshal([]byte(c.Verdict), &v); err != nil {
		return fmt.Errorf("读取检查 %s 的结论: %w", c.ID, err)
	}
	key := fmt.Sprintf(BackTagPrefix+"%s_%d", c.ID, r.Backs)
	if s.sent[r.ThreadID] == key {
		return nil // 送过了，在等 agent 读
	}
	_, err = s.th.Deliver(ctx, r.ThreadID, threads.AutoMessage{Text: backMessage(c.ID, int(r.Backs), v, r.Detail), Tag: key, Key: key, OwnerReply: r.Detail != ""}, func(err error) {
		if err != nil { // 没送到：下次核对时用同一个 Key 重送
			slog.Warn("退回去的话没送到，稍后重送", "thread", r.ThreadID, "err", err)
			s.unsent(r.ThreadID, key)
		}
	})
	if te, ok := errors.AsType[*threads.Error](err); ok {
		if te.Code == threads.CodeQuotaWaiting {
			return nil // 没有受理，保留已经写下的退回次数和主人补的话
		}
		s.enter(r, ReviewAsking, reasonBroke, te.Message)
		return nil
	}
	if err != nil {
		return err
	}
	s.sent[r.ThreadID] = key
	return nil
}

func (s *Service) unsent(threadID, key string) {
	go func() { // ack 可能在 Deliver 返回之前、持锁时就来
		s.reviewMu.Lock()
		defer s.reviewMu.Unlock()
		if s.sent[threadID] == key {
			delete(s.sent, threadID)
		}
	}()
}

// ---- 对话里发生了什么 ----

// progress 是进入这一步之后对话里多了什么。
type progress struct {
	// spoke：来了新的话（主人的，或别的线程、定时、GitHub 代他说的；退回去的与 Oryn 自己的提示不算）；sent：退回去的话到了。
	spoke, sent bool
	// rewound：进入这一步时的最后一条消息已经不在活动分支上。
	rewound bool
	// how 是最后一条消息停在什么上：workDone / workBroke / workStopped，空 = 还没有说完的答复。
	how, model string
	// tail 是最后一条消息的 seq：进入下一步时拿它当起点。再读一次的话，两次之间来的消息就漏了。
	tail int64
}

func (s *Service) since(ctx context.Context, threadID string, mark int64) (progress, error) {
	var p progress
	branch, err := s.th.MessageBranch(ctx, threadID)
	if err != nil {
		return p, err
	}
	last, met := true, mark == 0
	err = branch.Backward(ctx, func(e transcript.Entry) bool {
		if p.tail == 0 {
			p.tail = e.Seq
		}
		if e.Seq == mark {
			met = true
			return false
		}
		m, ok := transcript.ParseMessage(e)
		if !ok {
			return true
		}
		switch m.Role {
		case "assistant":
			if last {
				p.how, p.model = howEnded(m.StopReason), assistantModel(e)
			}
			last = false
		case "toolResult":
			last = false
		case "user":
			last = false
			switch {
			case m.Synthetic:
			case strings.HasPrefix(m.Text, CheckMessagePrefix):
				p.sent = true
			default:
				p.spoke = p.spoke || !ownNotice(m.Text)
			}
		}
		return true
	})
	p.rewound = !met
	if p.rewound {
		p.spoke = false
	}
	return p, err
}

// shipHead 是改动卡交付消息的开头，与 web 的 lib/turn-ship.ts 一致。
const shipHead = "Deliver the file changes from turn "

// ownNotice 认出不算新要求的消息：Oryn 自己在对话里插的提示与续跑，以及交付（只提交已有的改动，交付完不用再查一遍）。
func ownNotice(text string) bool {
	for _, head := range []string{"[Oryn] ", "[Oryn auto-resume", threads.RecoveryHead, shipHead} {
		if strings.HasPrefix(text, head) {
			return true
		}
	}
	return false
}

func howEnded(stop string) string {
	switch stop {
	case "stop", "":
		return workDone
	case "aborted":
		return workStopped
	case "error", "length":
		return workBroke
	}
	return "" // 停下来调用工具
}

func assistantModel(e transcript.Entry) string {
	var p struct {
		Message struct {
			Provider string `json:"provider"`
			Model    string `json:"model"`
		} `json:"message"`
	}
	if json.Unmarshal(e.Payload, &p) != nil || p.Message.Model == "" {
		return ""
	}
	return p.Message.Provider + "/" + p.Message.Model
}

// tail 是活动分支上最后一条消息的 seq；没有为 0。
func (s *Service) tail(ctx context.Context, threadID string) (int64, error) {
	return s.lastSeq(ctx, threadID, func(transcript.Entry) bool { return true })
}

// lastAsk 是主人（或代他说话的）最后一句的 seq。
func (s *Service) lastAsk(ctx context.Context, threadID string) (int64, error) {
	return s.lastSeq(ctx, threadID, func(e transcript.Entry) bool {
		m, ok := transcript.ParseMessage(e)
		return ok && m.Role == "user" && !m.Synthetic && !ownNotice(m.Text)
	})
}

func (s *Service) lastSeq(ctx context.Context, threadID string, ok func(transcript.Entry) bool) (int64, error) {
	branch, err := s.th.MessageBranch(ctx, threadID)
	if err != nil {
		return 0, err
	}
	var seq int64
	err = branch.Backward(ctx, func(e transcript.Entry) bool {
		if ok(e) {
			seq = e.Seq
		}
		return seq == 0
	})
	return seq, err
}

// rested 报告线程停稳了：停下超过 settleFor，也没有还在跑的后台子 agent（它们做完会把它叫醒）。没到时间就约好再看。
func (s *Service) rested(ctx context.Context, t db.Thread) (bool, error) {
	if t.State != threads.StateIdle && t.State != threads.StateError {
		return false, nil
	}
	busy, advising, err := s.th.Busy(ctx, t.ID)
	since := s.now().Sub(time.UnixMilli(t.StateChangedAt))
	if err != nil || busy || advising && since < advisorWait {
		return false, err
	}
	if left := s.limit.settle - since; left > 0 {
		time.AfterFunc(left, func() { s.touch(t.ID) })
		return false, nil
	}
	return true, nil
}

// aliasOf 是 role 直接指向的另一个 role；不是别名时为空。
func (s *Service) aliasOf(role string) string {
	if s.roles == nil {
		return ""
	}
	known := s.roles()
	if i := indexRole(known, role); i >= 0 {
		if next, ok := strings.CutPrefix(roleSelector(known[i]), "@"); ok {
			return next
		}
	}
	return ""
}

// roleSelector 是 role 首选的选择器，去掉思考档位。
func roleSelector(k agentcfg.KnownRole) string {
	sel, _, _ := strings.Cut(k.Selector, ",")
	sel = strings.TrimSpace(sel)
	if j := strings.LastIndexByte(sel, ':'); j > 0 && agentcfg.ValidThinkingLevel(sel[j+1:]) {
		sel = sel[:j]
	}
	return sel
}

// roleModel 解析一个角色现在用哪个模型（`provider/id`）；不知道时为空，由查完之后的核对兜底。
func (s *Service) roleModel(role string) string {
	if role == "" || s.roles == nil {
		return ""
	}
	known := s.roles()
	for range known { // 别名至多绕角色数那么多次
		i := indexRole(known, role)
		if i < 0 {
			return ""
		}
		sel := roleSelector(known[i])
		if next, ok := strings.CutPrefix(sel, "@"); ok {
			role = next
			continue
		}
		if strings.Contains(sel, "/") && !strings.HasPrefix(sel, "pi/") {
			return sel
		}
		return ""
	}
	return ""
}

func indexRole(known []agentcfg.KnownRole, role string) int {
	for i, k := range known {
		if k.Role == role {
			return i
		}
	}
	return -1
}

// askTitle 是等主人定的那一句；没谈拢的写出是哪一处。
func (s *Service) askTitle(ctx context.Context, r db.ThreadReview, lang int) string {
	pick := func(both ...string) string { return both[lang] }
	switch r.Reason {
	case reasonRounds:
		tries := fmt.Sprintf(pick("查了 %d 遍还没谈拢", "still not settled after %d checks"), r.Backs+1)
		var v apigen.ThreadCheckVerdict
		rows, err := s.st.Q.ListThreadChecks(ctx, r.ThreadID)
		if err != nil || len(rows) == 0 || json.Unmarshal([]byte(rows[0].Verdict), &v) != nil || len(v.Items) == 0 {
			return tries
		}
		first := v.Items[0].Title
		if n := len(v.Items); n > 1 {
			first = fmt.Sprintf(pick("%s等 %d 处", "%s and %d more"), first, n-lang)
		}
		return first + pick("，", ": ") + tries
	case ReasonSame:
		return pick("没查成，要换个人查吗？", "Not checked. Have someone else check it?")
	case ReasonQuota:
		return pick("额度用完了，没查成", "Out of quota, not checked")
	case ReasonTimeout:
		return pick("查了 20 分钟没查完", "The check took too long")
	}
	return pick("没查成，再查一次吗？", "Not checked. Try again?")
}
