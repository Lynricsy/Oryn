package coord

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/crosscheck"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 线程回报（契约 C3）：协调者 send_message / create_thread 时写一份登记（目标线程 → 回报对象，代号 gen 同时是投递标签），
// 目标线程这次投递的回合得到终态后向回报对象投递一次回报并消费登记。登记按（线程，回报对象）各一份：同一个协调对话再发
// 消息只替换自己的那份，几个协调对话的登记互不影响，投递状态、重试与范围判断各算各的。「登记 + 投递」与回报处理在 repMu 下互斥；
// Observer 回调只取 mu 入队。锁顺序 repMu → 线程锁。

// reportTagPrefix 是回报登记代号（= 投递标签）的前缀。
const reportTagPrefix = "rep_"

// sentBy 返回「正文是协调对话 conv 投递的消息」的判断：重启前写下的登记没有标签关联，回报时按它在转录里找本次投递的锚点
// （补充契约 C1.6）。登记时间之后 conv 发的第一条就是本次投递。只认首行里的对话 id：别的协调对话也可能在给同一条线程发
// 消息，而 Space 的名字可以改。
func sentBy(conv string) func(text string) bool {
	suffix := " (" + conv + ")" + sourceLineEnd
	return func(text string) bool {
		line, _, _ := strings.Cut(text, "\n")
		return strings.HasPrefix(line, sourceLineStart) && strings.HasSuffix(line, suffix)
	}
}

// repEvent 是排队的回报事件：状态变化、带标签投递的终态、补充、换人查，或条目入库、额度接续变化后的重查。
type repEvent struct {
	seq     uint64
	state   *threads.StateEvent
	turn    *threads.TurnEvent
	entries string
	// recovery 表示 entries 是额度接续变化的线程，只重查它的派发，不处理 Space 来信。
	recovery bool
	// supplement 是对已经回报过的回合的补充。
	supplement *threads.TurnEvent
	// review 是换人查停下来等主人，或已经结束（review.go）。
	review *reviewMoved
}

func (e repEvent) threadID() string {
	switch {
	case e.state != nil:
		return e.state.ThreadID
	case e.turn != nil:
		return e.turn.ThreadID
	case e.supplement != nil:
		return e.supplement.ThreadID
	case e.review != nil:
		return e.review.threadID
	}
	return e.entries
}

// push 入队一个事件并编号。调用方不持 mu。
func (s *Service) push(e repEvent) {
	s.mu.Lock()
	s.seq++
	e.seq = s.seq
	s.events = append(s.events, e)
	s.mu.Unlock()
	s.kick()
}

// kick 让 Run 立即走一轮；已有一次待处理的唤醒时合并。
func (s *Service) kick() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// StateChanged 实现 threads.Observer：只入队（回调持线程锁）。进入 error（任意前态），或由 working 进入 idle /
// awaiting_input 的变化才可能产生回报。主线（M19）的分段计数与静止定时器也在这里维护（只动内存与定时器）。
// 由 working 进入只剩控制面确认卡的 awaiting_input（StateEvent.CardsOnly）是回合结束，按 idle 处理（handleReport）。
func (s *Service) StateChanged(ev threads.StateEvent) {
	s.mainStateChanged(ev)
	s.recoveryOnWorking(ev)
	s.watchdogOnSettled(ev)
	s.gateTurnEnded(ev)
	s.attentionStateChanged(ev)
	s.computerTurnEnded(ev)
	s.todoDone.stateChanged(ev)
	switch {
	case ev.State == threads.StateError:
	case ev.Prev == threads.StateWorking && (ev.State == threads.StateIdle || ev.State == threads.StateAwaitingInput):
	default:
		return
	}
	s.push(repEvent{state: &ev})
}

// SessionSettled 实现 threads.SettleObserver：对话静止了，等着投给它的 Space 消息可以投。
func (s *Service) SessionSettled(string) {
	s.spaceMailDue.Store(true)
	s.kick()
}

// TurnEnded 实现 threads.Observer：回报登记的投递（标签 rep_…）与 Space 之间的消息（spm_…）得到终态时入队；受限投递（inr_…）的回合结束时结束
// 受限的一段（M26）；房间回合（rm_…）入队结算（M46）。
func (s *Service) TurnEnded(ev threads.TurnEvent) {
	switch {
	case strings.HasPrefix(ev.Tag, reportTagPrefix), strings.HasPrefix(ev.Tag, spaceMessageTagPrefix), strings.HasPrefix(ev.Tag, crosscheck.BackTagPrefix):
		s.push(repEvent{turn: &ev})
	case strings.HasPrefix(ev.Tag, inboxTagPrefix):
		s.restrictedTurnEnded(ev)
	case strings.HasPrefix(ev.Tag, proactiveTagPrefix):
		s.proactiveTurnEnded(ev)
	case strings.HasPrefix(ev.Tag, roomTagPrefix):
		s.roomTurnEnded(ev)
	}
}

// TurnSupplemented 实现 threads.SupplementObserver：回报过的回合又有补充时入队转达。
func (s *Service) TurnSupplemented(ev threads.TurnEvent) {
	if strings.HasPrefix(ev.Tag, reportTagPrefix) {
		s.push(repEvent{supplement: &ev})
	}
}

// EntriesAppended 实现 threads.Observer（契约 C1.7）：只有该线程有「非 tagged 登记且上次 RecoveredOutcomeMatch 为 !ok」时
// 才入队重查；O(1)，不读库。
func (s *Service) EntriesAppended(threadID string) {
	s.mu.Lock()
	need := s.recheck[threadID] || s.unread[threadID]
	s.mu.Unlock()
	if need {
		s.push(repEvent{entries: threadID})
	}
}

// RecoveryChanged 在线程锁下只入队。额度核实、停止或接续成功时不一定再有状态变化。
func (s *Service) RecoveryChanged(threadID string) {
	s.push(repEvent{entries: threadID, recovery: true})
}

// InputRequested 实现 threads.Observer：记下待答问题的标题，awaiting_input 的回报里给出。
func (s *Service) InputRequested(ev threads.InputEvent) {
	title := "plan proposal"
	if !ev.Plan {
		var f struct {
			Title   string `json:"title"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(ev.Frame, &f)
		title = f.Title
		if title == "" {
			title = f.Message
		}
	}
	s.mu.Lock()
	// 投递时先脱敏再截到 maxReportRunes（deliverReport），这里只防超长
	s.questions[ev.ThreadID] = truncRunes(title, threads.MaxTurnTextRunes)
	s.mu.Unlock()
	if !ev.Plan {
		s.attentionChanged()
	}
}

// InputResolved 实现 threads.Observer：待答请求解决后「等你的」可能变了（M48）。
func (s *Service) InputResolved(_, requestID string) {
	if requestID != threads.PlanRequestID {
		s.attentionChanged()
	}
}

// Seen 实现 threads.Observer：主人看到 Bot 主线时，回填它送达后还没被看过的每日回顾（M54）。
func (s *Service) Seen(threadID string) {
	s.markRecapSeen(threadID)
	s.markMainSeen(threadID)
}

// arm 在持 repMu 时写下一份新登记（只替换 reportTo 自己的上一份），返回代号。
func (s *Service) arm(ctx context.Context, target, reportTo string, requestedAt int64) (string, error) {
	gen := ids.New("rep")
	if err := s.st.Q.UpsertThreadReport(ctx, db.UpsertThreadReportParams{ThreadID: target, ReportTo: reportTo, RequestedAt: requestedAt, Gen: gen}); err != nil {
		return "", err
	}
	return gen, nil
}

// setArmed 记下本进程写下的登记 gen；seq 为登记前的事件序号，replaced 是被它替换的代号（没有则为空）。
func (s *Service) setArmed(gen string, seq uint64, replaced string) {
	s.mu.Lock()
	delete(s.armed, replaced)
	s.armed[gen] = seq
	s.mu.Unlock()
}

// curSeq 返回当前的事件序号。
func (s *Service) curSeq() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seq
}

// consume 按代号消费登记（回话窗口从此刻起算，见 replies.go），并清掉内存里的对应状态。调用方持 repMu。
func (s *Service) consume(ctx context.Context, threadID, gen string) {
	reportTo, err := s.st.Q.ConsumeThreadReport(context.WithoutCancel(ctx), db.ConsumeThreadReportParams{ThreadID: threadID, Gen: gen})
	switch {
	case err == nil:
		s.releaseReply(ctx, threadID, reportTo)
	case !errors.Is(err, sql.ErrNoRows):
		slog.Warn("coord: 删除回报登记失败", "thread", threadID, "err", err)
	}
	s.mu.Lock()
	delete(s.armed, gen)
	delete(s.held, gen)
	s.mu.Unlock()
}

// processReports 处理排队的事件；每个事件在 repMu 下处理（与「登记 + 投递」互斥）。
func (s *Service) processReports(ctx context.Context) {
	for {
		s.mu.Lock()
		evs := s.events
		s.events = nil
		s.mu.Unlock()
		if len(evs) == 0 {
			return
		}
		for _, ev := range evs {
			s.repMu.Lock()
			s.handleReport(ctx, ev)
			s.repMu.Unlock()
			if s.afterReport != nil {
				s.afterReport(ev.threadID())
			}
		}
	}
}

// reportBody 是回报包裹内的 JSON（C9.2）。
type reportBody struct {
	Title   string `json:"title"`
	Outcome string `json:"outcome"`
	Reply   string `json:"reply,omitempty"`
	// replies 是 Reply 的各段原文，有几段时按段分配长度（fitReply）。
	replies  []string
	Error    string `json:"error,omitempty"`
	Question string `json:"question,omitempty"`
	// StoppedBy 只在 outcome = aborted 时有：谁中止了回合（stopthread.go）。
	StoppedBy string `json:"stoppedBy,omitempty"`
	// Review 是换人查的结果；没查过时没有。
	Review *reviewResult `json:"review,omitempty"`
	// LinkedItems 是链接了这条线程的事项编号（M49）：Bot 不用回头翻就知道这份回报属于哪件事。放在 JSON 里而不是另起
	// 一行：Web 的回报解析要求首行之后就是包裹。
	LinkedItems []int64 `json:"linkedItems,omitempty"`
	// Continue 在 Reply 没给全时写明从哪里续读；Notice 说明主人结束等待或期间丢弃了几条回报。
	Continue string `json:"continue,omitempty"`
	// Corrects 只在更正里有：它更正的是哪一份「结果未确认」的回报。
	Corrects string `json:"corrects,omitempty"`
	Notice   string `json:"notice,omitempty"`
}

// 回报的 outcome 取值（TurnEvent.Status 之外）。
const outcomeNeedsInput = "needs_input"

// outcomeSupplement 是对上一份回报的补充：reply 只有补充的部分，线程没有重做，也不用再答复。
const outcomeSupplement = "supplement"

// handleReport 把一个事件交给目标线程的每一份登记，以及发给它的 Space 消息。调用方持 repMu。
func (s *Service) handleReport(ctx context.Context, ev repEvent) {
	id := ev.threadID()
	if ev.supplement != nil {
		s.addFix(ev.supplement.Tag, ev.supplement.Text)
		s.reportSupplement(ctx, *ev.supplement)
		return
	}
	waiting := false
	if !ev.recovery {
		if ev.entries != "" {
			s.stepReportsTo(ctx, id)
		}
		waiting = s.handleSpaceMessages(ctx, ev)
	}
	regs, err := s.st.Q.ListThreadReports(ctx, id)
	if err != nil {
		slog.Warn("coord: 读取回报登记失败", "thread", id, "err", err)
		if ev.turn != nil {
			s.disarm(ev.turn.Tag) // 这个终态不会再来一次：改从会话记录里找
		}
		waiting = true
	}
	for _, r := range regs {
		if s.handleRegistration(ctx, ev, r) {
			waiting = true
		}
	}
	// 状态与终态事件只会加上重查；条目事件逐份重查过，都有了结果才停
	s.mu.Lock()
	switch {
	case waiting:
		s.recheck[id] = true
	case ev.entries != "":
		delete(s.recheck, id)
	}
	s.mu.Unlock()
}

// handleRegistration 按契约 C3 的事件处理表（及 C1.6 / C1.7 对非 tagged 登记的修订）给一份登记处理一个事件。返回这份登记
// 是否还要等条目入库后重查。调用方持 repMu。
func (s *Service) handleRegistration(ctx context.Context, ev repEvent, r db.ThreadReport) (waiting bool) {
	id := r.ThreadID
	if r.Phase == phaseLate {
		return s.recheckLate(ctx, r)
	}
	if r.Phase != phaseWaiting {
		return false // 已有终态，在投递：由 stepReport 推进
	}
	if stopped, wait := s.reportRecovery(ctx, r); wait {
		return true
	} else if stopped != nil {
		// 取事件时可能已从等待变成停止，不能再等一次带原标签的 TurnEnded。
		return s.recheckUntagged(ctx, r)
	}
	s.mu.Lock()
	seq, tagged := s.armed[r.Gen]
	s.mu.Unlock()
	switch {
	case ev.turn != nil:
		// 只有本次投递的终态能消费登记（重启前排队的首条提示词带着同一代号，重启后照样结算）
		if ev.turn.Tag != r.Gen {
			if strings.HasPrefix(ev.turn.Tag, crosscheck.BackTagPrefix) {
				return s.fixEnded(ctx, r, *ev.turn)
			}
			return false
		}
		return s.settleTurn(ctx, r, *ev.turn)
	case ev.review != nil:
		if ev.review.question == "" {
			return s.releaseHeld(ctx, r)
		}
		s.deliverReport(ctx, r, threads.StateAwaitingInput, reportBody{Outcome: outcomeNeedsInput, Question: ev.review.question}, false)
	case ev.state != nil:
		st := *ev.state
		if tagged && ev.seq <= seq {
			return false // 登记之前的旧事件
		}
		switch {
		case st.State == threads.StateAwaitingInput && !st.CardsOnly:
			s.mu.Lock()
			q := s.questions[id]
			s.mu.Unlock()
			s.deliverReport(ctx, r, threads.StateAwaitingInput, reportBody{Outcome: outcomeNeedsInput, Question: q}, false)
		case st.State == threads.StateError && !st.PromptError:
			if !tagged { // 出错的可能是后面的回合
				out, ok, err := s.recovered(ctx, r)
				if err != nil {
					return true
				}
				if ok {
					s.finalFromTurn(ctx, r, out)
					return false
				}
			}
			s.deliverReport(ctx, r, threads.StateError, reportBody{Outcome: threads.TurnError, Error: st.Reason}, true)
		case st.State == threads.StateError || st.State == threads.StateIdle || st.CardsOnly:
			// 只剩控制面确认卡：agent 已结束回合，卡等的是主人而不是被回报的线程，与 idle 一样等终态（M42）
			if tagged {
				return false // 等 TurnEnded
			}
			return s.recheckUntagged(ctx, r)
		}
	default:
		if !tagged {
			return s.recheckUntagged(ctx, r)
		}
	}
	return false
}

// reportDropped 给回报对象的丢弃数加 n；下一条送达的回报里注明（takeDropped）。
func (s *Service) reportDropped(ctx context.Context, reportTo string, n int64) {
	if err := s.st.Q.AddReportDrops(context.WithoutCancel(ctx), db.AddReportDropsParams{ReportTo: reportTo, N: n}); err != nil {
		slog.Warn("coord: 记录丢弃的回报数失败", "reportTo", reportTo, "err", err)
	}
}

// reportLost 把不会再送的终态回报 r 计入丢弃数。线程已不在回报对象的范围内时不计：没送成的只是范围通知，回报本来就不给它。
func (s *Service) reportLost(ctx context.Context, r db.ThreadReport) {
	ctx = context.WithoutCancel(ctx)
	to, err := s.st.Q.GetThread(ctx, r.ReportTo)
	if err == nil {
		var t db.Thread
		if t, err = s.st.Q.GetThread(ctx, r.ThreadID); err == nil {
			var covered bool
			if covered, err = s.reportCovered(ctx, to, t); err == nil && !covered {
				return
			}
		}
	}
	if err != nil {
		slog.Warn("coord: 判断丢弃的回报是否在范围内失败", "thread", r.ThreadID, "reportTo", r.ReportTo, "err", err)
	}
	s.reportDropped(ctx, r.ReportTo, 1)
}

// takeDropped 取走回报对象的丢弃数，交给正要投出的回报；那条回报没送达时由调用方加回去。
func (s *Service) takeDropped(ctx context.Context, reportTo string) int64 {
	n, err := s.st.Q.TakeReportDrops(context.WithoutCancel(ctx), reportTo)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("coord: 读取丢弃的回报数失败", "reportTo", reportTo, "err", err)
	}
	return n
}

// recovered 从会话记录里找登记的那次投递的终态（补充契约 C1.6）；ok 为假时还没有定论，out 是一直没有新条目时该给出的结局。err 不为空表示
// 没查成：什么也没说明，登记要留着以后再查，不能当作没有结束记录。
func (s *Service) recovered(ctx context.Context, r db.ThreadReport) (out threads.TurnEvent, ok bool, err error) {
	out, ok, err = s.th.RecoveredOutcomeMatch(ctx, r.ThreadID, r.Gen, sentBy(r.ReportTo), r.RequestedAt)
	if err != nil {
		slog.Warn("coord: 查找回合终态失败，稍后再查", "thread", r.ThreadID, "err", err)
		return out, false, err
	}
	// 失败条目和恢复登记一起提交，可能刚好在事件处理期间入库。补扫和迟到的更正也不能抢报。
	if !ok || out.Status == threads.TurnError || out.Status == threads.TurnUnknown || out.Status == threads.TurnCompleted && s.reviews != nil {
		stopped, wait := s.reportRecovery(ctx, r)
		if wait {
			return threads.TurnEvent{}, false, errReportPending
		}
		// 退回去改时原派发的回合已成功，改到一半出错仍要报错。
		if stopped != nil && !out.NotRun && (out.Status != threads.TurnCompleted || s.reviewUnfinished(ctx, r.ThreadID) != nil) {
			// retry 已退叶但接续最终停了，原失败条目可能已不在活动分支。不能替还在排队的另一份派发结算。
			if !ok {
				n, err := s.st.Reader().CountWaitingTaggedSends(ctx, db.CountWaitingTaggedSendsParams{ThreadID: r.ThreadID, Tag: r.Gen})
				if err != nil || n != 0 {
					return out, false, err
				}
			}
			return *stopped, true, nil
		}
	}
	return out, ok, nil
}

// disarm 让登记不再等 TurnEnded，改从会话记录里找结局（EntriesAppended 与 settleRestedReports）。
func (s *Service) disarm(gen string) {
	s.mu.Lock()
	delete(s.armed, gen)
	s.mu.Unlock()
}

// settleTurn 处理登记的那次投递的 TurnEnded。没看到回合怎么结束的（与 agent 重新同步过）改从会话记录里找，返回是否还要等条目入库；
// 结束了但没看到正文的，正文也只取会话记录里它自己的。
func (s *Service) settleTurn(ctx context.Context, r db.ThreadReport, ev threads.TurnEvent) (waiting bool) {
	// prompt_result 可能先于失败条目到达。接续开着时，等原派发在活动分支上的结局，不使用旧的失败帧。
	if ev.Status == threads.TurnUnknown || ev.Status == threads.TurnError && !ev.Local && !ev.NotRun && s.th.RecoveryEnabled() {
		s.disarm(r.Gen)
		return s.recheckUntagged(ctx, r)
	}
	if !ev.HasText && !ev.Local {
		out, ok, err := s.recovered(ctx, r)
		if err != nil {
			s.disarm(r.Gen)
			return true
		}
		if ok {
			ev.Text, ev.Replies = out.Text, out.Replies
		}
	}
	if s.holdForReview(r, ev) {
		return false
	}
	s.finalFromTurn(ctx, r, ev)
	return false
}

// reportRestedAfter 是线程静止多久之后还没有定论，就不再等：条目通常随状态一起到。
const reportRestedAfter = time.Minute

// settleRestedReports 结掉不会再有结局的登记：控制面重启过、线程已静止一阵，会话记录里仍没有那个回合的结束记录。每分钟跑一次。
func (s *Service) settleRestedReports(ctx context.Context) {
	rows, err := s.st.Q.ListRestedThreadReports(ctx, s.nowMs()-reportRestedAfter.Milliseconds())
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("coord: 读取没有结局的回报登记失败", "err", err)
		}
		return
	}
	for _, r := range rows {
		// 等待期间无需联系环境追平会话。即使进程重启错过了通知，也按原代号补记进展。
		stopped, wait := s.reportRecovery(ctx, r)
		if wait {
			continue
		}
		// 会话记录追平之后仍没有，才算没有：正在补同步时继续等
		if ok, err := s.th.EntriesCurrent(ctx, r.ThreadID); err != nil || !ok {
			continue
		}
		s.repMu.Lock()
		s.settleRestedReport(ctx, r, stopped != nil)
		s.repMu.Unlock()
	}
}

func (s *Service) settleRestedReport(ctx context.Context, r db.ThreadReport, stopped bool) {
	cur, err := s.st.Q.GetThreadReportGen(ctx, db.GetThreadReportGenParams{ThreadID: r.ThreadID, Gen: r.Gen})
	if err != nil || cur.Phase != phaseWaiting {
		return // 已经结算、被替换
	}
	if stopped {
		s.recheckUntagged(ctx, cur)
		return
	}
	if s.reviewPending(ctx, r.ThreadID) {
		return
	}
	s.mu.Lock()
	_, tagged := s.armed[r.Gen]
	held := s.held[r.Gen] != nil
	s.mu.Unlock()
	if held {
		s.releaseHeld(ctx, cur) // 扣下之后没有等到查完的消息
		return
	}
	if tagged {
		return // 等 TurnEnded
	}
	if settled, err := s.th.TurnSettled(ctx, r.ThreadID); err != nil || !settled {
		return
	}
	if out, _, err := s.recovered(ctx, cur); err == nil {
		s.finalFromTurn(ctx, cur, out)
	}
}

// recheckUntagged 对非 tagged 登记查一次转录：有终态则回报并消费，否则保留登记、返回 true（等条目入库后再查，C1.7）。
func (s *Service) recheckUntagged(ctx context.Context, r db.ThreadReport) (waiting bool) {
	out, ok, _ := s.recovered(ctx, r)
	if ok && out.Status == threads.TurnCompleted && s.reviewPending(ctx, r.ThreadID) {
		return true // 查完再报
	}
	if ok {
		s.finalFromTurn(ctx, r, out)
	}
	return !ok
}

// finalFromTurn 以回合终态投递终态回报并消费登记（C2：正文只取 TurnEvent.Text，不拿线程最后一条回复代替：那可能是别的回合的）。
func (s *Service) finalFromTurn(ctx context.Context, r db.ThreadReport, ev threads.TurnEvent) {
	body := reportBody{Outcome: ev.Status, Error: ev.Error, StoppedBy: stoppedBy(ev, r.ReportTo), Reply: ev.Text, replies: ev.Replies}
	switch ev.Status {
	case threads.TurnCompleted:
		body.Review = s.reviewResultOf(ctx, r.ThreadID)
	case threads.TurnAborted:
		// 主人结束等待是中止，不是模型报错。说明不是线程的回复。
		if ev.Stop.Kind == threads.StoppedByOwner && ev.Error != "" {
			body.Notice, body.Error = ev.Error, ""
			body.Review = s.reviewUnfinished(ctx, r.ThreadID)
		}
	case threads.TurnError:
		body.Review = s.reviewUnfinished(ctx, r.ThreadID)
	}
	if r.Phase == phaseUpdate {
		body.Corrects = correctsText(r.Gen)
	}
	state := threads.StateIdle
	switch ev.Status {
	case threads.TurnError:
		state = threads.StateError
	case threads.TurnUnknown:
		// 不带线程现在的状态：之后可能已经跑过别的回合
		state, body.Error = threads.TurnUnknown, unconfirmedText(r.ThreadID)
	}
	s.deliverReport(ctx, r, state, body, true)
}

// noteReported 记下回报给了谁，之后的补充发给同一方。只留最近的，重启后不再补充。调用方持 repMu。
func (s *Service) noteReported(r db.ThreadReport) {
	const keep = 256
	if len(s.reported) >= keep {
		s.reported = slices.Delete(s.reported, 0, 1)
	}
	s.reported = append(s.reported, db.ThreadReport{ThreadID: r.ThreadID, ReportTo: r.ReportTo, Gen: r.Gen})
}

// reportSupplement 把回报之后的补充发给收过那份回报的一方。不登记、不重投：回报本身已经送到，丢了的计入丢弃数。调用方持 repMu。
func (s *Service) reportSupplement(ctx context.Context, ev threads.TurnEvent) {
	i := slices.IndexFunc(s.reported, func(r db.ThreadReport) bool { return r.Gen == ev.Tag })
	if i < 0 {
		return
	}
	s.deliverReport(ctx, s.reported[i], threads.StateIdle, reportBody{Outcome: outcomeSupplement, Reply: ev.Text, replies: ev.Replies}, false)
}

// unconfirmedText 是「未确认」回报的说明。
func unconfirmedText(threadID string) string {
	return "结果未确认：该回合中断，没有结束记录。不能当作已完成；用 read_thread threadId=" + threadID + " 看它做到了哪里"
}

// deliverReport 向回报对象投递一次回报。final 为真（终态回报）时先记下投出时间，omp 应答接受后才消费登记；投递失败
// 或应答报错时保留登记、退避后由 retryReports 重投（M40）。目标线程已离开回报对象（Space 协调者）的范围时改走
// reportOutOfScope，不判断脱敏。脱敏用的密钥暂时读不到时同样退避；解不开或重投次数用尽时送出不带正文的状态回报。回报对象
// 已归档 / 不存在、目标线程已不存在时按代号消费登记后丢弃；超过回报限速时丢弃这一条（终态的同时消费登记）。限速与投递失败
// 丢掉的计数，在下一条送达的回报里注明。body 里的文本由这里脱敏（回报对象是 Space 协调者时）并截断，调用方传原文。
func (s *Service) deliverReport(ctx context.Context, r db.ThreadReport, state string, body reportBody, final bool) {
	drop := func(why string) {
		slog.Info("coord: 丢弃线程回报", "thread", r.ThreadID, "reportTo", r.ReportTo, "why", why)
		s.consume(ctx, r.ThreadID, r.Gen)
	}
	to, err := s.st.Q.GetThread(ctx, r.ReportTo)
	if errors.Is(err, sql.ErrNoRows) || err == nil && to.ArchivedAt != nil {
		drop("report target archived or gone")
		return
	}
	var t db.Thread
	if err == nil {
		if t, err = s.st.Q.GetThread(ctx, r.ThreadID); errors.Is(err, sql.ErrNoRows) {
			drop("thread gone")
			return
		}
	}
	if err != nil {
		slog.Warn("coord: 读取回报的线程失败", "thread", r.ThreadID, "reportTo", r.ReportTo, "err", err)
		if final {
			s.deferReport(ctx, r, err)
		}
		return
	}
	// 先判断范围，再取正文与脱敏：线程可能在登记之后离开了 Space
	covered, err := s.reportCovered(ctx, to, t)
	if err != nil {
		slog.Warn("coord: 判断回报是否在 Space 的范围内失败", "thread", t.ID, "reportTo", to.ID, "err", err)
		if final {
			s.deferReport(ctx, r, err)
		}
		return
	}
	if !covered {
		s.reportOutOfScope(ctx, r, final)
		return
	}
	if !s.lim.allow(r.ReportTo+"|report", s.cfg.Now(), reportRules) {
		s.reportDropped(ctx, r.ReportTo, 1)
		if final {
			drop("report rate limit")
		}
		return
	}
	red, err := s.readRedactor(ctx, to, t.ID)
	switch {
	case err != nil && final && !errors.Is(err, errSecretUnreadable) && r.Attempts+1 < reportMaxAttempts:
		s.deferReport(ctx, r, err)
		return
	case err != nil:
		// 重试没有用（密钥解不开）、重投次数用尽，或这次回报不会重投（等输入）：照样告诉对方状态，不悄悄丢掉。标题、
		// 错误与问题都可能含密钥，一律不带，换成原因与怎样拿到正文
		body = reportBody{Outcome: body.Outcome, StoppedBy: body.StoppedBy, Error: errMessage(err) + withheldHint}
	default:
		body.Title = store.DisplayTitle(t.Title)
		body = body.redacted(red)
	}
	if len(body.replies) > 1 {
		body.Reply = strings.Join(body.replies, "\n\n")
	}
	switch {
	case utf8.RuneCountInString(body.Reply) <= maxReportRunes:
	case len(body.replies) > 1:
		body.Reply = transcript.JoinTexts(body.replies, maxReportRunes)
		body.Continue = fmt.Sprintf("回复分 %d 段，太长的只留了开头；用 read_thread threadId=%s 读全文", len(body.replies), t.ID)
	default:
		body.Continue = s.continueReply(ctx, t, body.Reply, red)
	}
	body.Reply, body.Question = truncRunes(body.Reply, maxReportRunes), truncRunes(body.Question, maxReportRunes)
	body.LinkedItems = s.linkedItems(ctx, t.ID)
	dropped := s.takeDropped(ctx, r.ReportTo)
	if dropped > 0 {
		body.Notice += fmt.Sprintf("期间丢弃了 %d 条回报（超过限速或投递失败）；用 list_threads 核对各线程的状态。", dropped)
	}
	text := reportText(t.ID, r.Gen, state, body)
	// ack 在线程锁下调用：库操作放到别的 goroutine。不是终态的回报不重投，没送达就计入丢弃数
	ack := func(err error) {
		if err != nil {
			go s.reportDropped(ctx, r.ReportTo, dropped+1)
		}
	}
	if final {
		now := s.nowMs()
		if err := s.markSent(ctx, r, now, state == threads.TurnUnknown); err != nil {
			slog.Warn("coord: 记录回报投出时间失败", "thread", t.ID, "err", err)
			s.deferReport(ctx, r, err) // 记不下来就不投：重启后会当成没投过
			return
		}
		ack = func(err error) {
			go func() {
				if err != nil && dropped > 0 {
					s.reportDropped(ctx, r.ReportTo, dropped)
				}
				s.reportAcked(context.WithoutCancel(ctx), r, err)
			}()
		}
	}
	// 回报以 steer 送达：回报对象正在工作时插进当前回合，不排到它整个回合之后
	m := threads.AutoMessage{Text: text, Steer: true}
	if final {
		m.Key, m.Peer = reportKey(r), r.ThreadID
	}
	if _, err := s.autoDeliverFn(ctx, r.ReportTo, m, ack); err != nil {
		slog.Warn("coord: 投递线程回报失败", "thread", t.ID, "reportTo", r.ReportTo, "err", err)
		if final {
			if dropped > 0 {
				s.reportDropped(ctx, r.ReportTo, dropped)
			}
			s.deferReport(ctx, r, err)
		} else {
			s.reportDropped(ctx, r.ReportTo, dropped+1)
		}
		return
	}
	if final {
		s.noteReported(r) // 投出之前的补充不单发：重投时正文从会话记录重取，已经带上
	}
	if to.Kind == threads.KindSpace {
		s.forgetScopeNotice(ctx, t.ID, to.ID)
	}
	if s.sentReport != nil {
		s.sentReport(r.ReportTo, text)
	}
}

// continueReply 写明回报里没给全的回复从哪里续读。reply 是（脱敏后、可能已截到 MaxTurnTextRunes 的）正文，偏移与
// read_thread 一致。对应条目还没入库时给不出 seq，改说怎样找到它。
func (s *Service) continueReply(ctx context.Context, t db.Thread, reply string, red *redact.Redactor) string {
	head := truncRunes(reply, maxReportRunes)
	var out string
	branch, err := s.th.MessageBranch(ctx, t.ID)
	if err == nil {
		looked := 0
		err = branch.Backward(ctx, func(e transcript.Entry) bool {
			m, ok := transcript.ParseMessage(e)
			if !ok || m.Role != "assistant" || strings.TrimSpace(m.Text) == "" {
				return true
			}
			if text := red.Text(m.Text); strings.HasPrefix(text, head) {
				out = fmt.Sprintf("%s，还剩 %d 字", toolRef(ToolReadThread)("threadId", t.ID, "seq", strconv.FormatInt(e.Seq, 10),
					"offset", strconv.Itoa(maxReportRunes), "check", readCheck(text)), utf8.RuneCountInString(text)-maxReportRunes)
				return false
			}
			looked++
			return looked < maxReadTail
		})
	}
	if err != nil {
		slog.Warn("coord: 查找回报正文的条目失败", "thread", t.ID, "err", err)
	}
	if out == "" {
		out = fmt.Sprintf("回复超过 %d 字，这里只有开头；用 read_thread threadId=%s 从头读", maxReportRunes, t.ID)
	}
	return out
}

// withheldHint 接在不带正文的回报的原因之后。
const withheldHint = ". This report therefore has no title, reply or error text; once that is fixed, use read_thread to read what the thread said"

// autoDeliverFn 是回报与恢复提示的投递入口（测试可替换以模拟投递失败与应答）。
func (s *Service) autoDeliverFn(ctx context.Context, threadID string, m threads.AutoMessage, ack func(error)) (func() bool, error) {
	if s.autoDeliver != nil {
		return s.autoDeliver(ctx, threadID, m, ack)
	}
	return s.th.Deliver(ctx, threadID, m, ack)
}

// reportAcked 处理 agent 对终态回报的应答。接受只说明它进了 agent 的队列，还没有读到：登记留着，等会话里出现它（stepReport）；报错的按发送
// 队列的记录判断是确定没送达还是不确定。在 ack 起的 goroutine 里调用，自己取 repMu（与「登记 + 投递」、回话鉴权互斥）。
func (s *Service) reportAcked(ctx context.Context, r db.ThreadReport, err error) {
	s.repMu.Lock()
	defer s.repMu.Unlock()
	if err != nil {
		slog.Warn("coord: 线程回报未被接受", "thread", r.ThreadID, "reportTo", r.ReportTo, "err", err)
	}
	cur, gerr := s.st.Q.GetThreadReportGen(ctx, db.GetThreadReportGenParams{ThreadID: r.ThreadID, Gen: r.Gen})
	if gerr != nil {
		return // 已结清；读不出来的由补扫接着
	}
	s.stepReport(ctx, cur, err)
}

const (
	// reportMaxAttempts 次投递失败后丢弃回报。
	reportMaxAttempts = 8
	reportBackoffBase = 10 * time.Second
	reportBackoffMax  = 5 * time.Minute
)

// deferReport 记一次失败：保留登记，next_at = now + min(5m, 10s·2^attempts)；第 reportMaxAttempts 次失败后丢弃。
func (s *Service) deferReport(ctx context.Context, r db.ThreadReport, cause error) {
	if r.Attempts+1 >= reportMaxAttempts {
		slog.Info("coord: 丢弃线程回报", "thread", r.ThreadID, "reportTo", r.ReportTo, "why", "delivery failed", "err", cause)
		s.reportLost(ctx, r)
		s.consume(ctx, r.ThreadID, r.Gen)
		return
	}
	wait := reportBackoffMax
	if r.Attempts < 5 {
		wait = min(reportBackoffMax, reportBackoffBase<<r.Attempts)
	}
	next := s.cfg.Now().Add(wait).UnixMilli()
	n, err := s.st.Q.DeferThreadReport(context.WithoutCancel(ctx), db.DeferThreadReportParams{NextAt: &next, ThreadID: r.ThreadID, Gen: r.Gen})
	switch {
	case err != nil:
		slog.Warn("coord: 记录回报重投时间失败", "thread", r.ThreadID, "err", err)
	case n == 0:
		s.reportLost(ctx, r) // 登记已经不在：没有可重投的了
	}
}

// linkedItems 是链接了线程的事项编号（M49）；读库失败时为空。
func (s *Service) linkedItems(ctx context.Context, threadID string) []int64 {
	its, err := s.st.Q.ListWorkItemsByLink(ctx, db.ListWorkItemsByLinkParams{Kind: "thread", Ref: threadID})
	if err != nil {
		return nil
	}
	var out []int64
	for _, it := range its {
		out = append(out, it.Number)
	}
	return out
}

// redacted 返回给 Space 协调者的正文：文本字段都脱敏，标题去掉 Nerd 字形图标。red 为 nil（其它回报对象）时原样返回：
// 标题上的图标 Web 要用。
func (b reportBody) redacted(red *redact.Redactor) reportBody {
	if red == nil {
		return b
	}
	replies := make([]string, len(b.replies))
	for i, r := range b.replies {
		replies[i] = red.Text(r)
	}
	b.replies = replies
	b.Title, b.Reply, b.Error, b.Question = readTitle(red, b.Title), red.Text(b.Reply), red.Text(b.Error), red.Text(b.Question)
	b.Notice = red.Text(b.Notice)
	return b
}

// reportText 是回报正文（C9.2）：首行只有线程 id、状态与登记代号（at-least-once 投递时用来识别重复；回话没有登记，
// gen 为空时省掉），来自线程的内容一律在包裹内的 JSON 里。
func reportText(threadID, gen, state string, body reportBody) string {
	head := "[Oryn thread report · automatic] " + threadID + " is now " + state
	if gen != "" {
		head += " (" + gen + ")"
	}
	return head + ".\n" + wrapUntrusted(threadID, body)
}
