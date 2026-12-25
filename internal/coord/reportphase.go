package coord

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 终态回报从投出到结清。投递的结果分三种（threads.SendArrival）：确定没有执行的重投；会话里有它的结清；不确定的不重投，留着登记继续找证据，
// 会话记录追平后仍没有，就告诉协调对话一次「这份回报没法确认」，此后登记仍留着，证据迟到时自动结清。
//
// 证据只认控制面写下的投递记录（收件的对话、这次投递的键、整条正文的摘要），不看正文里写着什么编号。回报、「待确认」通知、更正各用自己的
// 键，彼此的送达互不影响，也都只登记在原来这一行里，不产生新的登记。

// thread_reports.phase。
const (
	phaseWaiting = ""
	phaseReport  = "report"
	phaseCheck   = "check"
	phaseNote    = "note"
	phaseNoted   = "noted"
	phaseLate    = "late"
	phaseUpdate  = "update"
)

// stateUnconfirmed 是「待确认」通知首行里的状态，也是它的 outcome。
const stateUnconfirmed = "report_unconfirmed"

// reportCheckAfter 是会话记录追平之后再等多久才说没法确认。追平已经说明不会再有新条目，这一段只留给刚收下的条目落库。
const reportCheckAfter = time.Minute

// reportKey 是 r 正在投的那条消息的键：更正与原报告分开。「待确认」通知的键在 NoteKey 里。
func reportKey(r db.ThreadReport) string {
	if r.Phase == phaseUpdate {
		return r.Gen + "_update"
	}
	return r.Gen
}

func correctsText(gen string) string {
	return "更正 " + gen + "：之前回报的是「结果未确认」，现在找到了那个回合的结束记录，以这一份为准"
}

func (s *Service) markSent(ctx context.Context, r db.ThreadReport, now int64, unconfirmed bool) error {
	p := db.MarkThreadReportSentParams{SentAt: &now, Phase: phaseReport, ThreadID: r.ThreadID, Gen: r.Gen}
	if r.Phase == phaseUpdate {
		p.Phase = phaseUpdate
	}
	if unconfirmed {
		p.Unconfirmed = 1
	}
	s.watchReader(r.ReportTo)
	return s.st.Q.MarkThreadReportSent(context.WithoutCancel(ctx), p)
}

// watchReader 让协调对话 conv 有新条目入库时核对投给它的回报（EntriesAppended）。
func (s *Service) watchReader(conv string) {
	s.mu.Lock()
	s.unread[conv] = true
	s.mu.Unlock()
}

// retryReports 推进全部已有终态的登记（Run 启动时与每分钟）。
func (s *Service) retryReports(ctx context.Context) {
	now := s.nowMs()
	rows, err := s.st.Q.ListDueThreadReports(ctx, &now)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("coord: 读取待处理的回报失败", "err", err)
		}
		return
	}
	s.stepReports(ctx, rows)
}

// stepReportsTo 在协调对话 conv 有新条目入库后，核对投给它的回报。调用方持 repMu。
func (s *Service) stepReportsTo(ctx context.Context, conv string) {
	s.mu.Lock()
	need := s.unread[conv]
	s.mu.Unlock()
	if !need {
		return
	}
	rows, err := s.st.Q.ListThreadReportsTo(ctx, conv)
	if err != nil {
		slog.Warn("coord: 读取投给对话的回报失败", "conv", conv, "err", err)
		return
	}
	open := false
	for _, r := range rows {
		if (r.Phase == phaseReport || r.Phase == phaseUpdate || r.Phase == phaseNote) && r.NextAt == nil || r.Phase == phaseCheck {
			open = true
			s.stepReport(ctx, r, nil) // 到时候要通知的由补扫投
		}
	}
	if !open {
		s.mu.Lock()
		delete(s.unread, conv)
		s.mu.Unlock()
	}
}

func (s *Service) stepReports(ctx context.Context, rows []db.ThreadReport) {
	due := map[string][]db.ThreadReport{}
	for _, r := range rows {
		s.watchReader(r.ReportTo) // 重启前投出的，之后也随新条目核对
		s.repMu.Lock()
		if cur, err := s.st.Q.GetThreadReportGen(ctx, db.GetThreadReportGenParams{ThreadID: r.ThreadID, Gen: r.Gen}); err == nil {
			if s.stepReport(ctx, cur, nil) {
				due[cur.ReportTo] = append(due[cur.ReportTo], cur)
			}
		}
		s.repMu.Unlock()
	}
	for conv, list := range due {
		s.repMu.Lock()
		s.deliverNote(ctx, conv, list)
		s.repMu.Unlock()
	}
}

// stepReport 按投递的证据推进一份已有终态的登记。cause 不为空时是 agent 对这次投递报的错。返回真表示该告诉协调对话它没法确认了（几份合成
// 一条，由 stepReports 投）。调用方持 repMu。
func (s *Service) stepReport(ctx context.Context, r db.ThreadReport, cause error) (note bool) {
	if r.Phase == phaseWaiting {
		return false
	}
	if r.Phase == phaseLate {
		s.recheckLate(ctx, r)
		return false
	}
	early := r.NextAt != nil && *r.NextAt > s.nowMs()
	if early && r.Phase != phaseCheck {
		return false // 退避中
	}
	got, err := s.th.SendArrived(ctx, r.ReportTo, reportKey(r))
	if err != nil {
		slog.Warn("coord: 核对回报有没有送达失败，稍后再查", "thread", r.ThreadID, "reportTo", r.ReportTo, "err", err)
		return false
	}
	switch got {
	case threads.SendYes:
		s.reportRead(ctx, r)
		return false
	case threads.SendRemoved: // 主人从协调对话的排队区里移走的
		s.consume(ctx, r.ThreadID, r.Gen)
		return false
	case threads.SendNone: // 记了投出、发送队列里却没有：进程停在两步之间，或就是没收下
		if r.SentAt != nil && *r.SentAt >= s.bootedAt && cause == nil {
			return false
		}
	}
	switch r.Phase {
	case phaseReport, phaseUpdate:
		switch {
		case got == threads.SendPending:
		case got == threads.SendUnsure && r.Phase == phaseReport:
			s.setPhase(ctx, r, phaseCheck)
			s.awaitCurrent(r.ReportTo)
		case got == threads.SendUnsure: // 更正只发一次：不确定就留着找证据
		case cause != nil:
			s.deferReport(ctx, r, cause)
		case r.SentAt == nil || *r.SentAt < s.bootedAt:
			s.redeliver(ctx, r)
		default:
			s.deferReport(ctx, r, errNotDelivered)
		}
	case phaseCheck:
		if got != threads.SendUnsure {
			s.setPhase(ctx, r, phaseReport)
			return false
		}
		if r.NextAt == nil {
			s.awaitCurrent(r.ReportTo)
			return false
		}
		return !early
	case phaseNote:
		return s.stepNote(ctx, r, cause)
	}
	return false
}

// errNotDelivered 是发送队列确认没有送达、又没有别的原因可说时的错误。
var errNotDelivered = fmt.Errorf("the report was not delivered")

// redeliver 重投一份确定没有送达的回报或更正：正文从会话记录重取（与首次相同）；没有定论的按「未确认」回报，不拿线程现在的状态与最后一条
// 回复代替。调用方持 repMu。
func (s *Service) redeliver(ctx context.Context, r db.ThreadReport) {
	if out, _, err := s.recovered(ctx, r); err == nil {
		s.finalFromTurn(ctx, r, out)
	}
}

// reportRead 处理「协调对话读到了」：说的是「结果未确认」的，回合若还可能有结局就接着找，其余结清。调用方持 repMu。
func (s *Service) reportRead(ctx context.Context, r db.ThreadReport) {
	if r.Phase == phaseUpdate || r.Unconfirmed == 0 {
		s.consume(ctx, r.ThreadID, r.Gen)
		return
	}
	s.setPhase(ctx, r, phaseLate)
	r.Phase = phaseLate
	if s.recheckLate(ctx, r) {
		s.releaseReply(ctx, r.ThreadID, r.ReportTo)
		s.mu.Lock()
		s.recheck[r.ThreadID] = true
		s.mu.Unlock()
	}
}

// recheckLate 再找一次「结果未确认」的那个回合：找到结局就发一条更正；下一个回合已经开始、不会再有结局的结清。返回是否还要等。调用方持 repMu。
func (s *Service) recheckLate(ctx context.Context, r db.ThreadReport) (waiting bool) {
	out, ok, err := s.recovered(ctx, r)
	switch {
	case err != nil || !ok:
		return true
	case out.Status == threads.TurnUnknown:
		s.consume(ctx, r.ThreadID, r.Gen)
	default:
		s.setPhase(ctx, r, phaseUpdate)
		r.Phase, r.Attempts, r.NextAt, r.SentAt = phaseUpdate, 0, nil, nil
		s.finalFromTurn(ctx, r, out)
	}
	return false
}

func (s *Service) setPhase(ctx context.Context, r db.ThreadReport, phase string) {
	if err := s.st.Q.SetThreadReportPhase(context.WithoutCancel(ctx), db.SetThreadReportPhaseParams{Phase: phase, ThreadID: r.ThreadID, Gen: r.Gen}); err != nil {
		slog.Warn("coord: 记录回报进度失败", "thread", r.ThreadID, "phase", phase, "err", err)
	}
}

// awaitCurrent 等协调对话 conv 的会话记录追平，之后才开始算没法确认的时间；没追平的下一次补扫再问。同一个对话同时只问一次。
func (s *Service) awaitCurrent(conv string) {
	s.mu.Lock()
	busy := s.catching[conv]
	s.catching[conv] = true
	s.mu.Unlock()
	if busy {
		return
	}
	go func() {
		ctx := context.Background()
		ok, err := s.th.EntriesCurrent(ctx, conv)
		s.mu.Lock()
		delete(s.catching, conv)
		s.mu.Unlock()
		if err != nil || !ok {
			return
		}
		next := s.cfg.Now().Add(reportCheckAfter).UnixMilli()
		s.repMu.Lock()
		defer s.repMu.Unlock()
		if err := s.st.Q.StartReportChecks(ctx, db.StartReportChecksParams{NextAt: &next, ReportTo: conv}); err != nil {
			slog.Warn("coord: 记录回报核对时间失败", "conv", conv, "err", err)
		}
	}()
}

// deliverNote 告诉协调对话 conv：这几份回报没法确认它有没有读到。只说线程、编号、投出时间与去哪里看结果，不带标题与正文。调用方持 repMu。
func (s *Service) deliverNote(ctx context.Context, conv string, rows []db.ThreadReport) {
	ctx = context.WithoutCancel(ctx)
	to, err := s.st.Q.GetThread(ctx, conv)
	if err != nil || to.ArchivedAt != nil {
		return // 归档的对话恢复后再说；删除的连登记一起没了
	}
	key, now := rows[0].NoteKey, s.nowMs()
	if key == "" {
		key = rows[0].Gen + "_check"
	}
	var lines []string
	for _, r := range rows {
		where := toolRef(ToolReadThread)("threadId", r.ThreadID) + " 看结果"
		if t, err := s.st.Q.GetThread(ctx, r.ThreadID); err != nil {
			where = "线程已经不在"
		} else if ok, err := s.reportCovered(ctx, to, t); err != nil || !ok {
			where = "它已不在你能访问的范围内"
		}
		at := "时间不详"
		if r.ReportedAt != nil {
			at = time.UnixMilli(*r.ReportedAt).UTC().Format(time.RFC3339) + " 投出"
		}
		lines = append(lines, fmt.Sprintf("%s（线程 %s，%s）：%s", r.Gen, r.ThreadID, at, where))
		if err := s.st.Q.MarkThreadReportNoted(ctx, db.MarkThreadReportNotedParams{SentAt: &now, NoteKey: key, ThreadID: r.ThreadID, Gen: r.Gen}); err != nil {
			slog.Warn("coord: 记录待确认通知失败", "thread", r.ThreadID, "err", err)
			return
		}
	}
	s.watchReader(conv)
	body := reportBody{Outcome: stateUnconfirmed, Error: "下面的回报投给你之后，Oryn 或承载这个对话的进程停过，没法确认你有没有读到，没有自动重发，免得同一份处理两次。" +
		"这个对话里已经有同编号的回报就不用处理；没有的话自己去看：\n" + strings.Join(lines, "\n") + "\n每份只提醒这一次；list_threads 里还没确认的线程带 unconfirmedReport。"}
	m := threads.AutoMessage{Text: reportText(rows[0].ThreadID, rows[0].Gen, stateUnconfirmed, body), Steer: true, Key: key, Peer: rows[0].ThreadID}
	fail := func(err error) {
		for _, r := range rows {
			r.Phase, r.NoteKey, r.SentAt, r.NextAt = phaseNote, key, &now, nil
			s.stepNote(ctx, r, err)
		}
	}
	_, err = s.autoDeliverFn(ctx, conv, m, func(err error) {
		if err != nil {
			go func() {
				s.repMu.Lock()
				defer s.repMu.Unlock()
				fail(err)
			}()
		}
	})
	if err != nil {
		fail(err)
		return
	}
	if s.sentReport != nil {
		s.sentReport(conv, m.Text)
	}
}

// stepNote 按「待确认」通知自己的投递结果推进；返回真表示要（重）投。它送达与否不影响原报告。调用方持 repMu。
func (s *Service) stepNote(ctx context.Context, r db.ThreadReport, cause error) (deliver bool) {
	if r.SentAt == nil && r.NextAt != nil {
		return true // 退避到了
	}
	got, err := s.th.SendArrived(ctx, r.ReportTo, r.NoteKey)
	switch {
	case err != nil:
		slog.Warn("coord: 核对待确认通知有没有送达失败，稍后再查", "thread", r.ThreadID, "err", err)
	case got == threads.SendYes, got == threads.SendUnsure, got == threads.SendRemoved: // 不确定的也不再发：list_threads 里仍看得到
		s.setPhase(ctx, r, phaseNoted)
		s.releaseReply(ctx, r.ThreadID, r.ReportTo)
	case got == threads.SendPending, got == threads.SendNone && cause == nil && r.SentAt != nil && *r.SentAt >= s.bootedAt:
	case cause == nil && r.SentAt != nil && *r.SentAt < s.bootedAt:
		return true
	default:
		if cause == nil {
			cause = errNotDelivered
		}
		if r.Attempts+1 >= reportMaxAttempts {
			s.setPhase(ctx, r, phaseNoted)
			return false
		}
		s.deferReport(ctx, r, cause)
	}
	return false
}

// unconfirmedReport 是 list_threads / get_thread_status 里的一份没法确认的回报。
type unconfirmedReport struct {
	Report string `json:"report"`
	// SentAt 是它投出的时刻（毫秒）；Missing 说明没法确认的是什么：delivery = 你有没有读到它，outcome = 那个回合的结局。
	SentAt  int64  `json:"sentAt,omitempty"`
	Missing string `json:"missing"`
}

// unconfirmedReports 返回协调对话 conv 已被告知、仍没法确认的回报（线程 id → 最近的一份）。
func (s *Service) unconfirmedReports(ctx context.Context, conv string) (map[string]*unconfirmedReport, error) {
	rows, err := s.st.Q.ListThreadReportsTo(ctx, conv)
	if err != nil {
		return nil, err
	}
	out := map[string]*unconfirmedReport{}
	for _, r := range rows {
		if !slices.Contains([]string{phaseNote, phaseNoted, phaseLate}, r.Phase) {
			continue
		}
		u := &unconfirmedReport{Report: r.Gen, Missing: "delivery"}
		if r.Phase == phaseLate {
			u.Missing = "outcome"
		}
		if r.ReportedAt != nil {
			u.SentAt = *r.ReportedAt
		}
		out[r.ThreadID] = u
	}
	return out, nil
}
