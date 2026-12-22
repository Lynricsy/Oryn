package coord

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 线程回报（契约 C3）：协调者 send_message / create_thread 时写一份登记（目标线程 → 回报对象，代号 gen 同时是投递标签），
// 目标线程这次投递的回合得到终态后向回报对象投递一次回报并消费登记。「登记 + 投递」与回报处理在 repMu 下互斥；
// Observer 回调只取 mu 入队。锁顺序 repMu → 线程锁。

// reportTagPrefix 是回报登记代号（= 投递标签）的前缀。
const reportTagPrefix = "rep_"

// reportAnchor 是协调者投递的消息正文的开头（来源头行，见 sourceLine）：重启前写下的登记没有标签关联，
// 回报时按它在转录里找本次投递的锚点（补充契约 C1.6）。登记时间之后的第一条这样的消息就是本次投递——
// 同一目标线程只有一份登记，后来者替换。
const reportAnchor = "[Oryn message from "

// armedReport 是本进程内写下的登记：gen 为代号，seq 为登记前的事件序号（序号不大于它的状态事件属于登记之前）。
type armedReport struct {
	gen string
	seq uint64
}

// repEvent 是排队的回报事件：状态变化、带标签投递的终态、中途写完的回复，或「条目已入库」的重查（恰有其一）。
type repEvent struct {
	seq     uint64
	state   *threads.StateEvent
	turn    *threads.TurnEvent
	reply   *interimReply
	entries string
}

// interimReply 是 agent 写完最终回复、随即读入新消息接着做时的那条回复（threads.ReplyObserver）；tags 是它回答的投递。
type interimReply struct {
	threadID string
	tags     []string
	text     string
}

func (e repEvent) threadID() string {
	switch {
	case e.reply != nil:
		return e.reply.threadID
	case e.state != nil:
		return e.state.ThreadID
	case e.turn != nil:
		return e.turn.ThreadID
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
	switch {
	case ev.State == threads.StateError:
	case ev.Prev == threads.StateWorking && (ev.State == threads.StateIdle || ev.State == threads.StateAwaitingInput):
	default:
		return
	}
	s.push(repEvent{state: &ev})
}

// TurnEnded 实现 threads.Observer：回报登记的投递（标签 rep_…）得到终态时入队；受限投递（inr_…）的回合结束时结束
// 受限的一段（M26）；房间回合（rm_…）入队结算（M46）。
func (s *Service) TurnEnded(ev threads.TurnEvent) {
	switch {
	case strings.HasPrefix(ev.Tag, reportTagPrefix):
		s.push(repEvent{turn: &ev})
	case strings.HasPrefix(ev.Tag, inboxTagPrefix):
		s.restrictedTurnEnded(ev)
	case strings.HasPrefix(ev.Tag, proactiveTagPrefix):
		s.proactiveTurnEnded(ev)
	case strings.HasPrefix(ev.Tag, roomTagPrefix):
		s.roomTurnEnded(ev)
	}
}

// InterimReply 实现 threads.ReplyObserver：回报登记的投递得到了回复，但 run 接着做新消息，不会为它单独给终态。
func (s *Service) InterimReply(threadID string, tags []string, text string) {
	for _, t := range tags {
		if strings.HasPrefix(t, reportTagPrefix) {
			s.push(repEvent{reply: &interimReply{threadID: threadID, tags: tags, text: text}})
			return
		}
	}
}

// EntriesAppended 实现 threads.Observer（契约 C1.7）：只有该线程有「非 tagged 登记且上次 RecoveredOutcome 为 !ok」时
// 才入队重查；O(1)，不读库。
func (s *Service) EntriesAppended(threadID string) {
	s.mu.Lock()
	need := s.recheck[threadID]
	s.mu.Unlock()
	if need {
		s.push(repEvent{entries: threadID})
	}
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

// arm 在持 repMu 时写下一份新登记（替换旧的），返回代号。
func (s *Service) arm(ctx context.Context, target, reportTo string, requestedAt int64) (string, error) {
	gen := ids.New("rep")
	if err := s.st.Q.UpsertThreadReport(ctx, db.UpsertThreadReportParams{ThreadID: target, ReportTo: reportTo, RequestedAt: requestedAt, Gen: gen}); err != nil {
		return "", err
	}
	return gen, nil
}

// setArmed 记下本进程写下的登记（替换旧的；不再需要按条目重查）。
func (s *Service) setArmed(target string, a armedReport) {
	s.mu.Lock()
	s.armed[target] = a
	delete(s.recheck, target)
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
	if a, ok := s.armed[threadID]; ok && a.gen == gen {
		delete(s.armed, threadID)
	}
	delete(s.recheck, threadID)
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
	Title    string `json:"title"`
	Outcome  string `json:"outcome"`
	Reply    string `json:"reply,omitempty"`
	Error    string `json:"error,omitempty"`
	Question string `json:"question,omitempty"`
	// LinkedItems 是链接了这条线程的事项编号（M49）：Bot 不用回头翻就知道这份回报属于哪件事。放在 JSON 里而不是另起
	// 一行：Web 的回报解析要求首行之后就是包裹。
	LinkedItems []int64 `json:"linkedItems,omitempty"`
	// Continue 在 Reply 没给全时写明从哪里续读；Notice 是 Oryn 的说明（线程已接着做新消息、期间丢弃了几条回报）。
	Continue string `json:"continue,omitempty"`
	Notice   string `json:"notice,omitempty"`
}

// 回报的 outcome 取值（TurnEvent.Status 之外）。
const outcomeNeedsInput = "needs_input"

// handleReport 按契约 C3 的事件处理表（及 C1.6 / C1.7 对非 tagged 登记的修订）处理一个事件。调用方持 repMu。
func (s *Service) handleReport(ctx context.Context, ev repEvent) {
	id := ev.threadID()
	r, err := s.st.Q.GetThreadReport(ctx, id)
	if err == nil || errors.Is(err, sql.ErrNoRows) {
		s.earlierReplies(ctx, r, ev)
	}
	if errors.Is(err, sql.ErrNoRows) {
		s.mu.Lock()
		delete(s.recheck, id)
		s.mu.Unlock()
		return
	}
	if err != nil {
		slog.Warn("coord: 读取回报登记失败", "thread", id, "err", err)
		return
	}
	if ev.reply != nil || r.NextAt != nil || r.SentAt != nil {
		return // 中途回复已由 earlierReplies 处理；终态回报已投出等应答，或在退避中：由应答与 retryReports 处理（M40）
	}
	s.mu.Lock()
	a, has := s.armed[id]
	s.mu.Unlock()
	tagged := has && a.gen == r.Gen
	switch {
	case ev.turn != nil:
		// 只有本次投递的终态能消费登记（重启前排队的首条提示词带着同一代号，重启后照样结算）
		if ev.turn.Tag != r.Gen {
			return
		}
		s.finalFromTurn(ctx, r, *ev.turn)
	case ev.state != nil:
		st := *ev.state
		if tagged && ev.seq <= a.seq {
			return // 登记之前的旧事件
		}
		switch {
		case st.State == threads.StateAwaitingInput && !st.CardsOnly:
			s.mu.Lock()
			q := s.questions[id]
			s.mu.Unlock()
			s.deliverReport(ctx, r, threads.StateAwaitingInput, reportBody{Outcome: outcomeNeedsInput, Question: q}, false, false)
		case st.State == threads.StateError && !st.PromptError:
			s.deliverReport(ctx, r, threads.StateError, reportBody{Outcome: threads.TurnError, Error: st.Reason}, false, true)
		case st.State == threads.StateError:
			if tagged {
				return // 等 TurnEnded
			}
			if out, ok := s.recovered(ctx, r); ok {
				s.finalFromTurn(ctx, r, out)
				return
			}
			s.deliverReport(ctx, r, threads.StateError, reportBody{Outcome: threads.TurnError}, false, true)
		case st.State == threads.StateIdle || st.CardsOnly:
			// 只剩控制面确认卡：agent 已结束回合，卡等的是主人而不是被回报的线程，与 idle 一样等终态（M42）
			if tagged {
				return // 等 TurnEnded
			}
			s.recheckUntagged(ctx, r)
		}
	default:
		if !tagged {
			s.recheckUntagged(ctx, r)
		}
	}
}

// supersede 记下被新消息顶替的登记 prev。它的回复还没写完时，写完照样送达 prev 的回报对象（earlierReplies）；终态回报
// 已在退避中的，这一顶替就再也送不出去，计入丢弃数（已投出、等应答的由 reportAcked 处理）。调用方持 repMu。
func (s *Service) supersede(ctx context.Context, prev db.ThreadReport) {
	switch {
	case prev.NextAt != nil:
		s.reportDropped(ctx, prev.ReportTo, 1)
	case prev.SentAt == nil:
		s.mu.Lock()
		s.superseded[prev.Gen] = prev.ReportTo
		s.mu.Unlock()
	}
}

// earlierReplies 送达不会由当前登记 r（可能没有，此时为零值）的终态带出的回复：
//   - agent 写完回复就读入了新消息（ev.reply）；
//   - 被顶替的登记自己的终态到了（ev.turn），正文回答的是它，而不同时回答当前登记那次投递。
//
// 每份正文对同一个回报对象只送一次。不消费当前登记，之后的终态照常回报。归属不明（Answers 里没有这次投递）时不送：
// 正文多半就是当前登记的终态要带的那一份。调用方持 repMu。
func (s *Service) earlierReplies(ctx context.Context, r db.ThreadReport, ev repEvent) {
	var tags []string
	body := reportBody{Outcome: threads.TurnCompleted}
	switch {
	case ev.reply != nil:
		tags, body.Reply = ev.reply.tags, ev.reply.text
	case ev.turn != nil:
		tags = ev.turn.Answers
		body.Outcome, body.Error, body.Reply = ev.turn.Status, ev.turn.Error, ev.turn.Text
	default:
		return
	}
	// 回报对象 → 用哪个代号写进首行
	to := map[string]string{}
	covered := ""
	s.mu.Lock()
	for _, tag := range tags {
		if target, ok := s.superseded[tag]; ok {
			delete(s.superseded, tag)
			to[target] = tag
		} else if r.Gen != "" && tag == r.Gen {
			if ev.reply != nil {
				to[r.ReportTo] = tag
			} else {
				covered = r.ReportTo // 当前登记的终态带的就是这份正文
			}
		}
	}
	if ev.turn != nil {
		delete(s.superseded, ev.turn.Tag)
	}
	s.mu.Unlock()
	body.Notice = "The thread has already gone on to a newer message; this is its reply to the earlier one."
	for target, gen := range to {
		if target != covered {
			s.deliverReport(ctx, db.ThreadReport{ThreadID: ev.threadID(), ReportTo: target, Gen: gen}, threads.StateWorking, body, false, false)
		}
	}
}

// reportDropped 给回报对象的丢弃数加 n；下一条送达的回报里注明（takeDropped）。
func (s *Service) reportDropped(ctx context.Context, reportTo string, n int64) {
	if err := s.st.Q.AddReportDrops(context.WithoutCancel(ctx), db.AddReportDropsParams{ReportTo: reportTo, N: n}); err != nil {
		slog.Warn("coord: 记录丢弃的回报数失败", "reportTo", reportTo, "err", err)
	}
}

// takeDropped 取走回报对象的丢弃数，交给正要投出的回报；那条回报没送达时由调用方加回去。
func (s *Service) takeDropped(ctx context.Context, reportTo string) int64 {
	n, err := s.st.Q.TakeReportDrops(context.WithoutCancel(ctx), reportTo)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("coord: 读取丢弃的回报数失败", "reportTo", reportTo, "err", err)
	}
	return n
}

// recovered 从转录推断非 tagged 登记那次投递的终态（补充契约 C1.6）。
func (s *Service) recovered(ctx context.Context, r db.ThreadReport) (threads.TurnEvent, bool) {
	out, ok, err := s.th.RecoveredOutcome(ctx, r.ThreadID, reportAnchor, r.RequestedAt)
	if err != nil {
		slog.Warn("coord: 推断回合终态失败", "thread", r.ThreadID, "err", err)
		return threads.TurnEvent{}, false
	}
	return out, ok
}

// recheckUntagged 对非 tagged 登记查一次转录：有终态则回报并消费，否则保留登记、等条目入库后再查（C1.7）。
func (s *Service) recheckUntagged(ctx context.Context, r db.ThreadReport) {
	if out, ok := s.recovered(ctx, r); ok {
		s.finalFromTurn(ctx, r, out)
		return
	}
	s.mu.Lock()
	s.recheck[r.ThreadID] = true
	s.mu.Unlock()
}

// finalFromTurn 以回合终态投递终态回报并消费登记（C2：正文取 TurnEvent.Text；HasText 为假时才读库）。
func (s *Service) finalFromTurn(ctx context.Context, r db.ThreadReport, ev threads.TurnEvent) {
	body := reportBody{Outcome: ev.Status, Error: ev.Error}
	if ev.HasText {
		body.Reply = ev.Text
	}
	state := threads.StateIdle
	if ev.Status == threads.TurnError {
		state = threads.StateError
	}
	s.deliverReport(ctx, r, state, body, !ev.HasText, true)
}

// deliverReport 向回报对象投递一次回报。final 为真（终态回报）时先记下投出时间，omp 应答接受后才消费登记；投递失败
// 或应答报错时保留登记、退避后由 retryReports 重投（M40）。回报对象已归档 / 不存在、目标线程已不存在时按代号消费登记后
// 丢弃；超过回报限速时丢弃这一条（终态的同时消费登记）。限速与投递失败丢掉的计数，在下一条送达的回报里注明。readReply 为真时正文从库里取最后一条回复（没有看到回合的 agent_end）。body 里的文本由这里脱敏
// （回报对象是 Space 协调者时）并截断，调用方传原文。
func (s *Service) deliverReport(ctx context.Context, r db.ThreadReport, state string, body reportBody, readReply, final bool) {
	drop := func(why string) {
		slog.Info("coord: 丢弃线程回报", "thread", r.ThreadID, "reportTo", r.ReportTo, "why", why)
		s.consume(ctx, r.ThreadID, r.Gen)
	}
	to, err := s.st.Q.GetThread(ctx, r.ReportTo)
	if err != nil || to.ArchivedAt != nil {
		drop("report target archived or gone")
		return
	}
	if !s.lim.allow(r.ReportTo+"|report", s.cfg.Now(), reportRules) {
		s.reportDropped(ctx, r.ReportTo, 1)
		if final {
			drop("report rate limit")
		}
		return
	}
	t, err := s.st.Q.GetThread(ctx, r.ThreadID)
	if err != nil {
		drop("thread gone")
		return
	}
	red, err := s.readRedactor(ctx, to, t.ID)
	switch {
	case err != nil && final && !errors.Is(err, errSecretUnreadable):
		s.deferReport(ctx, r, err)
		return
	case err != nil:
		// 重试没有用（密钥解不开），或这次回报不会重投（等输入）：照样告诉对方状态，内容换成原因，不悄悄丢掉
		body = reportBody{Outcome: body.Outcome, Error: errMessage(err)}
	default:
		if readReply {
			if body.Reply, err = s.lastAssistantText(ctx, t, threads.MaxTurnTextRunes); err != nil {
				slog.Warn("coord: 读取线程回复失败", "thread", t.ID, "err", err)
			}
		}
		body.Title = t.Title
		body = body.redacted(red)
	}
	if utf8.RuneCountInString(body.Reply) > maxReportRunes {
		body.Continue = s.continueReply(ctx, t, body.Reply, red)
	}
	body.Reply, body.Question = truncRunes(body.Reply, maxReportRunes), truncRunes(body.Question, maxReportRunes)
	body.LinkedItems = s.linkedItems(ctx, t.ID)
	dropped := s.takeDropped(ctx, r.ReportTo)
	if dropped > 0 {
		body.Notice = strings.TrimSpace(fmt.Sprintf("%s 期间丢弃了 %d 条回报（超过限速或投递失败）；用 list_threads 核对各线程的状态。", body.Notice, dropped))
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
		if err := s.st.Q.MarkThreadReportSent(ctx, db.MarkThreadReportSentParams{SentAt: &now, ThreadID: r.ThreadID, Gen: r.Gen}); err != nil {
			slog.Warn("coord: 记录回报投出时间失败", "thread", t.ID, "err", err)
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
	if _, err := s.autoDeliverFn(ctx, r.ReportTo, threads.AutoMessage{Text: text, Steer: true}, ack); err != nil {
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
				out = fmt.Sprintf("read_thread threadId=%s seq=%d offset=%d，还剩 %d 字", t.ID, e.Seq, maxReportRunes, utf8.RuneCountInString(text)-maxReportRunes)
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
		out = fmt.Sprintf("回复超过 %d 字；先用 read_thread threadId=%s 找到它的 seq，再带 offset=%d 续读", maxReportRunes, t.ID, maxReportRunes)
	}
	return out
}

// autoDeliverFn 是回报与恢复提示的投递入口（测试可替换以模拟投递失败与应答）。
func (s *Service) autoDeliverFn(ctx context.Context, threadID string, m threads.AutoMessage, ack func(error)) (func() bool, error) {
	if s.autoDeliver != nil {
		return s.autoDeliver(ctx, threadID, m, ack)
	}
	return s.th.Deliver(ctx, threadID, m, ack)
}

// reportAcked 处理终态回报的应答：接受则消费登记，报错则退避重投。按代号操作：登记已被替换时什么也不改。
// 在 ack 起的 goroutine 里调用，自己取 repMu（consume 与「登记 + 投递」、回话鉴权互斥）。
func (s *Service) reportAcked(ctx context.Context, r db.ThreadReport, err error) {
	s.repMu.Lock()
	defer s.repMu.Unlock()
	if err == nil {
		s.consume(ctx, r.ThreadID, r.Gen)
		return
	}
	slog.Warn("coord: 线程回报未被接受", "thread", r.ThreadID, "reportTo", r.ReportTo, "err", err)
	s.deferReport(ctx, r, err)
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
		s.reportDropped(ctx, r.ReportTo, 1)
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
		s.reportDropped(ctx, r.ReportTo, 1) // 等应答期间登记被新消息顶替：没有可重投的了
	}
}

// retryReports 重投到期的终态回报（Run 启动时与每分钟）：退避已到的，以及重启前已投出、没等到应答的。正文从转录
// 重推（与首次相同）；推不出终态时按线程当前状态回报，回复从库里取。
func (s *Service) retryReports(ctx context.Context) {
	now := s.nowMs()
	rows, err := s.st.Q.ListDueThreadReports(ctx, db.ListDueThreadReportsParams{Now: &now, BootedAt: &s.bootedAt})
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("coord: 读取待重投的回报失败", "err", err)
		}
		return
	}
	for _, r := range rows {
		s.repMu.Lock()
		s.redeliverReport(ctx, r)
		s.repMu.Unlock()
	}
}

// redeliverReport 重投一份登记的终态回报。调用方持 repMu。
func (s *Service) redeliverReport(ctx context.Context, r db.ThreadReport) {
	cur, err := s.st.Q.GetThreadReport(ctx, r.ThreadID)
	if err != nil || cur.Gen != r.Gen {
		return // 已消费或已被新登记替换
	}
	if out, ok := s.recovered(ctx, cur); ok {
		s.finalFromTurn(ctx, cur, out)
		return
	}
	t, err := s.st.Q.GetThread(ctx, cur.ThreadID)
	if err != nil {
		s.deliverReport(ctx, cur, threads.StateError, reportBody{Outcome: threads.TurnError}, false, true) // 线程不在：丢弃
		return
	}
	if t.State == threads.StateError {
		s.deliverReport(ctx, cur, threads.StateError, reportBody{Outcome: threads.TurnError}, false, true)
		return
	}
	s.deliverReport(ctx, cur, t.State, reportBody{Outcome: threads.TurnUnknown}, true, true)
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
	b.Title, b.Reply, b.Error, b.Question = readTitle(red, b.Title), red.Text(b.Reply), red.Text(b.Error), red.Text(b.Question)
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
