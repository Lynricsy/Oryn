package coord

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 线程离开 Space 协调者的范围之后（Space 换项目、线程移出、项目删除），之前的回报登记与回话窗口还在。投递前按当前归属
// 重查：不在范围内的不送正文、标题、状态与错误，只告诉协调者「这条线程不在可访问范围内了」，每次离开只说一次
// （space_scope_notices）。线程回到范围内后，之后的回报照常；离开期间的正文不补送。

// outcomeOutOfScope 是这种通知的状态与 outcome。
const outcomeOutOfScope = "out_of_scope"

// errReplyOutOfScope 告诉回话的线程消息没有送达。
var errReplyOutOfScope = ctlErr(CodeForbidden, "not delivered: this thread is no longer within the scope of that Space conversation "+
	"(it left the Space or its project); tell the owner in this thread instead")

// reportCovered 报告线程 t 的内容现在能否送给协调对话 to：只约束 Space 协调者。
func (s *Service) reportCovered(ctx context.Context, to, t db.Thread) (bool, error) {
	if to.Kind != threads.KindSpace {
		return true, nil
	}
	sp, err := s.spaceOf(ctx, to)
	if err != nil {
		return false, err
	}
	return spaceCovers(sp, t.SpaceID, t.ProjectID), nil
}

// reportOutOfScope 代替一次回报：需要时送出范围通知；终态回报照常消费登记（通知投递失败则退避重投）。调用方持 repMu。
func (s *Service) reportOutOfScope(ctx context.Context, r db.ThreadReport, final bool) {
	var ack func(error)
	if final {
		now := s.nowMs()
		if err := s.markSent(ctx, r, now, false); err != nil {
			slog.Warn("coord: 记录回报投出时间失败", "thread", r.ThreadID, "err", err)
			s.deferReport(ctx, r, err)
			return
		}
		ack = func(err error) {
			go func() {
				ctx := context.WithoutCancel(ctx)
				if err != nil {
					s.forgetScopeNotice(ctx, r.ThreadID, r.ReportTo)
				}
				s.reportAcked(ctx, r, err)
			}()
		}
	}
	// 重启前已投出、没等到应答的（SentAt 非空）再送一次：那条通知可能没有送达
	key := ""
	if final {
		key = reportKey(r)
	}
	sent, err := s.tellOutOfScope(ctx, r.ReportTo, r.ThreadID, r.Gen, key, r.SentAt != nil, ack)
	switch {
	case err != nil:
		slog.Warn("coord: 投递范围通知失败", "thread", r.ThreadID, "reportTo", r.ReportTo, "err", err)
		if final {
			s.deferReport(ctx, r, err)
		}
	case !sent && final:
		s.consume(ctx, r.ThreadID, r.Gen)
	}
}

// tellOutOfScope 告诉 Space 协调对话 conv：线程 thread 已不在它的范围内。这次离开已经说过（again 为真时不看）或超过回报
// 限速时不送，返回 false。key 是终态回报的去重键（AutoMessage.Key）。调用方持 repMu。
func (s *Service) tellOutOfScope(ctx context.Context, conv, thread, gen, key string, again bool, ack func(error)) (bool, error) {
	n, err := s.st.Q.InsertScopeNotice(ctx, db.InsertScopeNoticeParams{ThreadID: thread, ConvID: conv, CreatedAt: s.nowMs()})
	if err != nil {
		return false, err
	}
	if n == 0 && !again {
		return false, nil
	}
	if !s.lim.allow(conv+"|report", s.cfg.Now(), reportRules) {
		s.forgetScopeNotice(ctx, thread, conv) // 没有说成，下次再说
		return false, nil
	}
	text := reportText(thread, gen, outcomeOutOfScope, reportBody{Outcome: outcomeOutOfScope,
		Error: thread + " is no longer within the scope you can access: it left this Space or the Space's project. " +
			"Nothing it says is delivered to you while that lasts, and this is said only once. Schedules you set on it are paused and never resume on their own; " +
			"set_schedule can still pause or delete them by threadId, and can resume them once the thread is back within scope."})
	m := threads.AutoMessage{Text: text, Steer: true}
	if key != "" {
		m.Key, m.Peer = key, thread
	}
	if _, err := s.autoDeliverFn(ctx, conv, m, ack); err != nil {
		s.forgetScopeNotice(ctx, thread, conv)
		return false, err
	}
	if s.sentReport != nil {
		s.sentReport(conv, text)
	}
	return true, nil
}

// forgetScopeNotice 清掉「已说过」的记录：线程的回报又正常送达了，或通知没有送成。
func (s *Service) forgetScopeNotice(ctx context.Context, thread, conv string) {
	if err := s.st.Q.DeleteScopeNotice(context.WithoutCancel(ctx), db.DeleteScopeNoticeParams{ThreadID: thread, ConvID: conv}); err != nil {
		slog.Warn("coord: 清除范围通知记录失败", "thread", thread, "conv", conv, "err", err)
	}
}

// MayResume 实现 threads.Coordinator：控制面重启前受理、还没写给 agent 的消息，在 Space 已不管那条工作线程、或那个协调对话已经不在时不再
// 投递。threadID 是收件方，peer 是另一方：派发的收件方是工作线程，回报的收件方是协调对话。peer 为空的是升级之前派发的，按登记的代号 tag 找；
// 找不到派发者的不投；不是派发的照常投递。
func (s *Service) MayResume(ctx context.Context, threadID, peer, tag string) bool {
	if peer == "" {
		r, err := s.st.Q.GetThreadReportGen(ctx, db.GetThreadReportGenParams{ThreadID: threadID, Gen: tag})
		if errors.Is(err, sql.ErrNoRows) {
			return !strings.HasPrefix(tag, reportTagPrefix)
		}
		if err != nil {
			slog.Warn("coord: 读取重启前派发的消息的登记失败，按不能处理", "thread", threadID, "err", err)
			return false
		}
		peer = r.ReportTo
	}
	conv, err := s.st.Q.GetThread(ctx, peer)
	var t db.Thread
	if err == nil {
		t, err = s.st.Q.GetThread(ctx, threadID)
	}
	if err == nil && conv.Kind == threads.KindWork {
		conv, t = t, conv
	}
	var covered bool
	if err == nil {
		covered, err = s.reportCovered(ctx, conv, t)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Warn("coord: 判断重启前派发的消息能否继续投递失败，按不能处理", "thread", threadID, "err", err)
	}
	return covered
}
