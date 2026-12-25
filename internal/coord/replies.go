package coord

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 工作线程回话：协调对话（全局助手、Bot、Space 协调者）经 send_message / create_thread 给工作线程发消息时写下回报登记
// （reports.go）。登记还在时（回合多长都一样）该线程可以用 thread.send（`oryn thread reply / send <对话 id>`）给这个对话
// 补发消息；登记被消费（回报已送出或丢弃）或被别的协调对话替换时记下释放时间，之后 replyWindow 内仍可回话。正文与回报
// 一样包在 untrusted 包裹里（outcome = message），首行同回报但不带登记代号：协调对话按回报处理，不会把它当成主人的话。

// replyWindow 是回报登记结束（消费或被替换）之后、线程仍可以回话的时长。
const replyWindow = 24 * time.Hour

// outcomeMessage 是回话在回报包裹里的 outcome。
const outcomeMessage = "message"

// releaseReply 记下线程 thread 给协调对话 conv 的回报登记结束了（回话窗口从此刻起算）。失败只记日志：只影响之后的回话。
func (s *Service) releaseReply(ctx context.Context, thread, conv string) {
	if err := s.st.Q.ReleaseThreadReplyGrant(context.WithoutCancel(ctx), db.ReleaseThreadReplyGrantParams{
		ThreadID: thread, ReplyTo: conv, ReleasedAt: s.nowMs(),
	}); err != nil {
		slog.Warn("coord: 记录回话窗口失败", "thread", thread, "conv", conv, "err", err)
	}
}

// trimReplyGrants 删掉已过回话窗口的记录。
func (s *Service) trimReplyGrants(ctx context.Context) {
	if err := s.st.Q.TrimThreadReplyGrants(ctx, s.cfg.Now().Add(-replyWindow).UnixMilli()); err != nil && ctx.Err() == nil {
		slog.Warn("coord: 裁剪回话窗口失败", "err", err)
	}
}

// errReplyDenied 是不在回话窗口内时的错误。
var errReplyDenied = ctlErr(CodeForbidden, "a Bot or Space conversation can only be messaged by a thread it messaged, "+
	"while that thread's report to it is pending or within 24 hours after the report was delivered; "+
	"answer its messages in your reply instead (the final reply of the turn is delivered back to it automatically)")

// canReply 报告 c 现在能否给协调对话 to 回话：c 的回报登记指向 to，或 to 的登记结束不到 replyWindow。持 repMu 读：
// send_message 在 repMu 下先写登记再投递、投递失败回滚，不加锁会把还没投递成功的临时登记当成授权；登记的消费
// （删除登记 + 记释放时间）同样在 repMu 下，读不到两步之间的中间态。只在读的时候持锁，投递在锁外。
func (s *Service) canReply(ctx context.Context, c, to string) (bool, error) {
	s.repMu.Lock()
	defer s.repMu.Unlock()
	r, err := s.st.Q.GetThreadReport(ctx, c)
	switch {
	case err == nil && r.ReportTo == to:
		return true, nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return false, err
	}
	at, err := s.st.Q.GetThreadReplyGrant(ctx, db.GetThreadReplyGrantParams{ThreadID: c, ReplyTo: to})
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return at >= s.cfg.Now().Add(-replyWindow).UnixMilli(), nil
}

// replyToConversation 是 thread.send 的目标为协调对话时的处理：需要在回话窗口内，按线程对限频，并计入该对话的回报额度。
func (s *Service) replyToConversation(ctx context.Context, c, to db.Thread, message string, steer bool) error {
	if to.ArchivedAt != nil {
		return ctlErr(CodeForbidden, to.ID+" is archived")
	}
	ok, err := s.canReply(ctx, c.ID, to.ID)
	if err != nil {
		return err
	}
	if !ok {
		return errReplyDenied
	}
	if strings.TrimSpace(message) == "" {
		return ctlErr("invalid_params", "message is required")
	}
	if utf8.RuneCountInString(message) > maxReportRunes {
		return ctlErr("invalid_params", "messages to Bot and Space conversations are limited to 4000 characters")
	}
	now := s.cfg.Now()
	if !s.lim.allow(c.ID+"|reply|"+to.ID, now, threadReplyRules) {
		return ctlErr(CodeRateLimited, "reply limit reached for this conversation (10 per 10 minutes)")
	}
	covered, err := s.reportCovered(ctx, to, c)
	if err != nil {
		return asCtlErr(err)
	}
	if !covered {
		s.repMu.Lock()
		_, err := s.tellOutOfScope(ctx, to.ID, c.ID, "", false, nil)
		s.repMu.Unlock()
		if err != nil {
			return asCtlErr(err)
		}
		return errReplyOutOfScope
	}
	if !s.lim.allow(to.ID+"|report", now, reportRules) {
		return ctlErr(CodeRateLimited, to.ID+" is receiving too many thread reports; try again later")
	}
	red, err := s.readRedactor(ctx, to, c.ID)
	if err != nil {
		return asCtlErr(err)
	}
	body := reportBody{Title: store.DisplayTitle(c.Title), Outcome: outcomeMessage, Reply: message, LinkedItems: s.linkedItems(ctx, c.ID)}
	text := reportText(c.ID, "", c.State, body.redacted(red))
	if _, err := s.autoDeliverFn(ctx, to.ID, threads.AutoMessage{Text: text, Steer: steer}, nil); err != nil {
		return asCtlErr(err)
	}
	if to.Kind == threads.KindSpace {
		s.forgetScopeNotice(ctx, c.ID, to.ID)
	}
	if s.sentReport != nil {
		s.sentReport(to.ID, text)
	}
	return nil
}
