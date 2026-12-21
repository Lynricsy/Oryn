package coord

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 工作线程回话：协调对话（全局助手、Bot、Space 协调者）经 send_message / create_thread 给工作线程发消息时记一份授权，
// 之后 replyWindow 内该线程可以用 thread.send（`oryn thread send <对话 id>`）给它补发消息。正文与回报一样包在
// untrusted 包裹里（outcome = message），首行同回报但不带登记代号：协调对话按回报处理，不会把它当成主人的话。
// 回合结束时的最终回复仍由线程回报自动送回（reports.go），回话只用于回报之外的补充（例如稍后才有结果）。

// replyWindow 是协调对话最后一次给线程发消息之后、线程可以回话的时长。
const replyWindow = 24 * time.Hour

// outcomeMessage 是回话在回报包裹里的 outcome。
const outcomeMessage = "message"

// grantReply 记下协调对话 conv 给工作线程 thread 发过消息（刷新回话窗口）。失败只记日志：授权缺失只影响之后的回话。
func (s *Service) grantReply(ctx context.Context, thread, conv string) {
	if err := s.st.Q.UpsertThreadReplyGrant(context.WithoutCancel(ctx), db.UpsertThreadReplyGrantParams{
		ThreadID: thread, ReplyTo: conv, GrantedAt: s.nowMs(),
	}); err != nil {
		slog.Warn("coord: 记录回话授权失败", "thread", thread, "conv", conv, "err", err)
	}
}

// trimReplyGrants 删掉已过回话窗口的授权。
func (s *Service) trimReplyGrants(ctx context.Context) {
	if err := s.st.Q.TrimThreadReplyGrants(ctx, s.cfg.Now().Add(-replyWindow).UnixMilli()); err != nil && ctx.Err() == nil {
		slog.Warn("coord: 裁剪回话授权失败", "err", err)
	}
}

// errReplyDenied 是没有有效回话授权时的错误。
var errReplyDenied = ctlErr(CodeForbidden, "Bot and Space conversations can only be messaged by a thread within 24 hours after they last messaged it; "+
	"answer their messages in your reply instead (the final reply of the turn is delivered back to them automatically)")

// replyToConversation 是 thread.send 的目标为协调对话时的处理：需要 to 在回话窗口内给 c 发过消息，按线程对限频，
// 并计入该对话的回报额度。
func (s *Service) replyToConversation(ctx context.Context, c, to db.Thread, message string, steer bool) error {
	if to.ArchivedAt != nil {
		return ctlErr(CodeForbidden, to.ID+" is archived")
	}
	at, err := s.st.Q.GetThreadReplyGrant(ctx, db.GetThreadReplyGrantParams{ThreadID: c.ID, ReplyTo: to.ID})
	if errors.Is(err, sql.ErrNoRows) {
		return errReplyDenied
	}
	if err != nil {
		return err
	}
	now := s.cfg.Now()
	if at < now.Add(-replyWindow).UnixMilli() {
		return errReplyDenied
	}
	if strings.TrimSpace(message) == "" {
		return ctlErr("invalid_params", "message is required")
	}
	if utf8.RuneCountInString(message) > maxReportRunes {
		return ctlErr("invalid_params", "messages to Bot and Space conversations are limited to 4000 characters")
	}
	if !s.lim.allow(c.ID+"|reply|"+to.ID, now, threadReplyRules) {
		return ctlErr(CodeRateLimited, "thread.send limit reached for this conversation (10 per 10 minutes)")
	}
	if !s.lim.allow(to.ID+"|report", now, reportRules) {
		return ctlErr(CodeRateLimited, to.ID+" is receiving too many thread reports; try again later")
	}
	body := reportBody{Title: c.Title, Outcome: outcomeMessage, Reply: message, LinkedItems: s.linkedItems(ctx, c.ID)}
	text := reportText(c.ID, "", c.State, body)
	if _, err := s.autoDeliverFn(ctx, to.ID, threads.AutoMessage{Text: text, Steer: steer}, nil); err != nil {
		return asCtlErr(err)
	}
	if s.sentReport != nil {
		s.sentReport(to.ID, text)
	}
	return nil
}
