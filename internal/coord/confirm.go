package coord

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 确认卡（M19 步骤 2.1）：删除与对外公开类的助手工具不直接执行，而是在该对话里挂一张确认卡（控制面发起的
// confirm 请求，threads.RequestUI）。主人在卡片或通知上作答后由 orynd 执行，结果以自动消息回到对话；模型拿不到
// 替主人作答的途径——应答只经客户端的 ui.response 或通知的一触作答到达，并且不写进 agent 流。
const (
	// confirmTTL 是确认卡的有效期：超过后置 expired、撤回卡片。
	confirmTTL = 24 * time.Hour
	// confirmSweepEvery 是过期检查的间隔。
	confirmSweepEvery = time.Hour
	// maxPendingConfirms 是每个对话同时待答的确认卡上限。
	maxPendingConfirms = 5
	// confirmSummaryMax 是确认卡正文的缺省字数上限。
	confirmSummaryMax = 2000
)

// 确认卡的状态（assistant_confirmations.state）。
const (
	confirmPending  = "pending"
	confirmApproved = "approved"
	confirmRejected = "rejected"
	confirmExpired  = "expired"
	confirmFailed   = "failed"
)

// confirmExec 执行一条主人已批准的确认；args 是 requestConfirm 时的 Args。detail 非空时作为结果消息的第二段
// （如分享链接、失败的具体原因）；返回错误时该确认记 failed、错误码进结果消息。
type confirmExec func(ctx context.Context, row db.AssistantConfirmation, args json.RawMessage) (detail string, err error)

// onConfirm 登记 action 的执行函数；须在 New 里（Run 之前）调用。
func (s *Service) onConfirm(action string, fn confirmExec) { s.confirmers[action] = fn }

// confirmReq 是一张确认卡的内容。
type confirmReq struct {
	// Action 是工具名，也是审计动作名与 Web 文案键 assistant.confirm.<action>。
	Action string
	// Target 是目标对象 id（线程、项目、Space、orb…），进结果消息的首行。
	Target string
	// TargetLabel 是目标的显示名（标题、名字）；空 = Target。
	TargetLabel string
	// Title 是卡片标题的英文一句（客户端没有对应文案时显示），如 `Delete thread "x" (thr_…)?`。
	Title string
	// Summary 是卡片正文，按 SummaryMax 截断。
	Summary string
	// SummaryMax 是正文的字数上限；0 = confirmSummaryMax。只给正文本身已有上限、必须全文上卡的场合放宽（演示学来的技能）。
	SummaryMax int
	// AuditThread / AuditSchedule 是审计记录的目标线程与定时（可空）。
	AuditThread, AuditSchedule string
	// AuditSummary 是批准执行后写进操作记录的摘要；空 = Summary。
	AuditSummary string
	// Args 是执行函数需要的参数（编成 JSON 存库）。
	Args any
	// Extra 是并进卡片帧 `oryn` 对象的额外字段（专用卡片的客户端渲染用，如 MCP 授权卡的 mcpKey、serverUrl）。
	Extra map[string]string
	// Card 是结构化卡面（帧 `oryn.card`，见 confirm_card.go）；nil = 客户端只显示 title / message。
	Card *confirmCard
	// Deadline（UTC 毫秒）非零时是批准的截止时刻：到点仍未批准的卡提前过期、不执行（一次性定时的触发时间等）。
	Deadline int64
}

// confirmParams 是 assistant_confirmations.params：卡片的显示字段（重启后重建请求帧用）、审计目标与执行参数。
type confirmParams struct {
	Title         string            `json:"title"`
	TargetLabel   string            `json:"targetLabel"`
	AuditThread   string            `json:"auditThread,omitempty"`
	AuditSchedule string            `json:"auditSchedule,omitempty"`
	AuditSummary  string            `json:"auditSummary,omitempty"`
	Args          json.RawMessage   `json:"args,omitempty"`
	Extra         map[string]string `json:"extra,omitempty"`
	Card          *confirmCard      `json:"card,omitempty"`
	Deadline      int64             `json:"deadline,omitempty"`
}

// confirmSubjectMax 是结果消息里对象名的字数上限。
const confirmSubjectMax = 80

// requestConfirm 在对话 c 里挂一张确认卡并返回工具结果 {status: "awaiting_owner", confirmationId}。
// 该对话待答的确认卡已有 maxPendingConfirms 张时回 rate_limited。审计在主人作答、动作真正执行后才写。
// M46：发生在房间回合里时，房间另写一条只读的卡片帖（卡仍只在这个 1:1 对话里）。
func (s *Service) requestConfirm(ctx context.Context, c toolCtx, r confirmReq) (any, error) {
	if _, ok := s.confirmers[r.Action]; !ok {
		return nil, fmt.Errorf("coord: no confirmation executor for %q", r.Action)
	}
	n, err := s.st.Q.CountPendingAssistantConfirmations(ctx, c.ThreadID)
	if err != nil {
		return nil, err
	}
	if n >= maxPendingConfirms {
		return nil, errf(CodeRateLimited, "%d confirmations are already waiting for the owner in this conversation; wait for their answers first", n)
	}
	args, err := json.Marshal(r.Args)
	if err != nil {
		return nil, err
	}
	if r.TargetLabel == "" {
		r.TargetLabel = r.Target
	}
	en := s.st.OwnerEnglish(ctx)
	if r.Card != nil && !en {
		r.Title = cmp.Or(r.Card.titleZH(), r.Title)
	}
	summary := truncRunes(r.Summary, cmp.Or(r.SummaryMax, confirmSummaryMax))
	if r.Card != nil {
		r.Card.SummaryTruncated = r.Card.SummaryTruncated || summary != r.Summary
	}
	if r.Deadline != 0 {
		// 通知只看正文：截止写在末尾，不会被截掉
		by := s.ownerTime(ctx, r.Deadline, en)
		if en {
			summary += "\n\nApprove before " + by + "; after that the card expires and nothing runs."
		} else {
			summary += "\n\n请在 " + by + " 之前批准；过了这个时间卡片作废，什么都不会执行。"
		}
		if r.Card != nil {
			r.Card.Deadline = r.Deadline
		}
	}
	params, err := json.Marshal(confirmParams{Title: r.Title, TargetLabel: r.TargetLabel, AuditThread: r.AuditThread, AuditSchedule: r.AuditSchedule, AuditSummary: r.AuditSummary,
		Args: args, Extra: r.Extra, Card: r.Card, Deadline: r.Deadline})
	if err != nil {
		return nil, err
	}
	row := db.AssistantConfirmation{
		ID: ids.New("cfm"), ThreadID: c.ThreadID, Action: r.Action, Target: r.Target, Summary: summary,
		Params: string(params), State: confirmPending, CreatedAt: s.nowMs(),
	}
	if err := s.st.Q.InsertAssistantConfirmation(ctx, db.InsertAssistantConfirmationParams{
		ID: row.ID, ThreadID: row.ThreadID, Action: row.Action, Target: row.Target, Summary: row.Summary, Params: row.Params, CreatedAt: row.CreatedAt,
	}); err != nil {
		return nil, err
	}
	if err := s.showConfirm(ctx, row); err != nil {
		code := errCode(err)
		now := s.nowMs()
		if _, e := s.st.Q.DecideAssistantConfirmation(context.WithoutCancel(ctx), db.DecideAssistantConfirmationParams{
			State: confirmFailed, Error: &code, DecidedAt: &now, ID: row.ID,
		}); e != nil {
			slog.Warn("coord: 记录确认卡失败", "confirmation", row.ID, "err", e)
		}
		return nil, err
	}
	s.noteConfirmDue(r.Deadline)
	s.postRoomCard(ctx, s.roomTurnOf(ctx, c.ThreadID, c.OwnerTurn, c.TurnTag), s.threadBotID(ctx, c.ThreadID), row.ID, row.Action, r.Title, "")
	return map[string]any{
		"status": "awaiting_owner", "confirmationId": row.ID,
		"note": "Waiting for the owner's confirmation. The result will arrive as an automatic message in this conversation; do not call the tool again.",
	}, nil
}

// showConfirm 把确认卡作为 confirm 请求挂到对话上（RequestUI 对同一 id 幂等）。
func (s *Service) showConfirm(ctx context.Context, row db.AssistantConfirmation) error {
	if row.Action == actionGateReview {
		return s.showGateCard(ctx, row)
	}
	var p confirmParams
	_ = json.Unmarshal([]byte(row.Params), &p)
	if p.TargetLabel == "" {
		p.TargetLabel = row.Target
	}
	if p.Title == "" {
		p.Title = row.Action + " " + row.Target + "?"
	}
	oryn := map[string]any{}
	for k, v := range p.Extra {
		oryn[k] = v
	}
	oryn["action"], oryn["targetLabel"] = row.Action, p.TargetLabel
	if p.Card != nil {
		p.Card.ParamsTruncated = p.Card.cut()
		p.Card.FullTextUnavailable = p.Card.ParamsTruncated || (p.Card.Diff != nil && p.Card.Diff.Omitted)
		oryn["card"] = p.Card
	}
	frame, err := json.Marshal(map[string]any{
		"type": "extension_ui_request", "id": row.ID, "method": "confirm", "title": p.Title, "message": row.Summary,
		"oryn": oryn,
	})
	if err != nil {
		return err
	}
	if err := s.th.RequestUI(ctx, row.ThreadID, frame); err != nil {
		return err
	}
	if p.Card != nil && p.Card.Op == opClearTodos {
		// 快照与挂卡之间也可能有人已清空；重启重挂时同样核对。
		s.expireEmptyClear(ctx, row, p)
		if current, err := s.st.Q.GetAssistantConfirmation(ctx, row.ID); err == nil && current.State == confirmExpired {
			s.th.WithdrawUIWithReason(ctx, row.ThreadID, row.ID, apigen.ResolutionNothingLeft)
		}
	}
	return nil
}

// UIAnswered 实现 threads.Coordinator：主人对控制面发起的待答请求作答。视图的阻塞作答（vwa_）交给在等的调用；其余是
// 确认卡：pending → approved / rejected 是 CAS，同一张卡至多执行一次；批准后执行登记的动作（失败改记 failed），真正执行
// 过的写审计（origin = owner），最后把结果以自动消息投递回对话。
func (s *Service) UIAnswered(ctx context.Context, threadID, requestID string, response json.RawMessage) {
	if strings.HasPrefix(requestID, viewAwaitIDPrefix) {
		s.viewAnswered(threadID, requestID, response)
		return
	}
	row, err := s.st.Q.GetAssistantConfirmation(ctx, requestID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("coord: 读取确认卡失败", "confirmation", requestID, "err", err)
		}
		return
	}
	if row.ThreadID != threadID || row.State != confirmPending {
		return
	}
	if row.Action == actionGateReview {
		s.gateAnswered(ctx, row, response)
		return
	}
	var resp struct {
		Confirmed *bool `json:"confirmed"`
	}
	_ = json.Unmarshal(response, &resp)
	state := confirmRejected
	if resp.Confirmed != nil && *resp.Confirmed {
		state = confirmApproved
	}
	var p confirmParams
	_ = json.Unmarshal([]byte(row.Params), &p)
	now := s.nowMs()
	if state == confirmApproved && s.expireEmptyClear(ctx, row, p) {
		return
	}
	if state == confirmApproved && p.Deadline != 0 && now >= p.Deadline {
		// 过了批准截止（每分钟的检查还没轮到它）：按过期处理，不执行
		s.expireConfirmation(ctx, row)
		return
	}
	n, err := s.st.Q.DecideAssistantConfirmation(ctx, db.DecideAssistantConfirmationParams{State: state, DecidedAt: &now, ID: row.ID})
	if err != nil {
		slog.Warn("coord: 记录确认卡应答失败", "confirmation", row.ID, "err", err)
		return
	}
	if n == 0 {
		return // 已在别处作答或过期
	}
	if state == confirmRejected {
		s.deliverConfirm(ctx, row, "rejected by the owner.", "")
		return
	}
	detail, err := s.execConfirmed(ctx, row, p.Args)
	if err != nil {
		code := errCode(err)
		if e := s.st.Q.SetAssistantConfirmationResult(context.WithoutCancel(ctx), db.SetAssistantConfirmationResultParams{
			State: confirmFailed, Error: &code, ID: row.ID,
		}); e != nil {
			slog.Warn("coord: 记录确认卡结果失败", "confirmation", row.ID, "err", e)
		}
	}
	s.audit(ctx, threads.KindAssistant, row.ThreadID, true, row.Action, p.AuditThread, p.AuditSchedule, cmp.Or(p.AuditSummary, row.Summary), err)
	if err != nil {
		if detail == "" {
			detail = errMessage(err)
		}
		s.deliverConfirm(ctx, row, "approved but failed: "+errCode(err)+".", detail)
		return
	}
	s.deliverConfirm(ctx, row, "approved and done.", detail)
}

// execConfirmed 调用 action 登记的执行函数。
func (s *Service) execConfirmed(ctx context.Context, row db.AssistantConfirmation, args json.RawMessage) (string, error) {
	fn, ok := s.confirmers[row.Action]
	if !ok {
		return "", errf(CodeInvalid, "unknown confirmation action %q", row.Action)
	}
	return fn(ctx, row, args)
}

// deliverConfirm 把确认结果投递回发起的对话：首行 `[Oryn confirmation · automatic] <action> <target>: <outcome>`；
// 对象名（卡面的 object，否则目标显示名）与 target 不同时紧接一行 `Subject: "<对象名>"`（Go 引号串，客户端据此显示
// 「你批准了：设置定时「x」」）；detail 非空时另起一段。房间回合里出的卡（M46）先同步房间卡片帖的状态，末尾再附一句房间上下文。
func (s *Service) deliverConfirm(ctx context.Context, row db.AssistantConfirmation, outcome, detail string) {
	text := "[Oryn confirmation · automatic] " + row.Action + " " + row.Target + ": " + outcome
	if subject := confirmSubject(row); subject != "" {
		text += "\nSubject: " + strconv.Quote(subject)
	}
	if detail != "" {
		text += "\n\n" + truncRunes(detail, 4000)
	}
	if note := s.roomCardSettled(ctx, row.ID); note != "" {
		text += "\n\n" + note
	}
	if _, err := s.th.Deliver(context.WithoutCancel(ctx), row.ThreadID, threads.AutoMessage{Text: text}, nil); err != nil {
		slog.Warn("coord: 投递确认结果失败", "confirmation", row.ID, "thread", row.ThreadID, "err", err)
		return
	}
	if s.sentConfirm != nil {
		s.sentConfirm(row.ThreadID, text)
	}
}

// confirmSubject 是结果消息里的对象名：有卡面时是卡面的 object（可以为空），否则目标显示名；与 target 相同时为空。
// 换行压成空格，截到 confirmSubjectMax 字。
func confirmSubject(row db.AssistantConfirmation) string {
	var p confirmParams
	_ = json.Unmarshal([]byte(row.Params), &p)
	subject := p.TargetLabel
	if p.Card != nil {
		subject = p.Card.Object
	}
	subject = oneLineText(subject)
	if subject == row.Target {
		return ""
	}
	if utf8.RuneCountInString(subject) > confirmSubjectMax {
		subject = truncRunes(subject, confirmSubjectMax-1) + "…"
	}
	return subject
}

// noteConfirmDue 记下一张带批准截止的卡：比已知最早的截止更早时替换。
func (s *Service) noteConfirmDue(deadline int64) {
	if deadline == 0 {
		return
	}
	for {
		cur := s.confirmDue.Load()
		if cur != 0 && cur <= deadline {
			return
		}
		if s.confirmDue.CompareAndSwap(cur, deadline) {
			return
		}
	}
}

// expireDueConfirmations 让过了批准截止仍待答的确认卡过期（撤回卡片、按过期告知对话），并重算剩下的最早截止。
// 还没到已知最早的截止时不扫库。
func (s *Service) expireDueConfirmations(ctx context.Context) {
	due := s.confirmDue.Load()
	now := s.nowMs()
	if due == 0 || now < due {
		return
	}
	// 先清零再扫库：之后新挂的卡经 noteConfirmDue 记下，不会被这里覆盖掉；之前挂的都在扫到的行里
	if !s.confirmDue.CompareAndSwap(due, 0) {
		return // 刚记下了更早的截止，下一分钟再看
	}
	rows, err := s.st.Q.ListPendingAssistantConfirmations(ctx)
	if err != nil {
		s.noteConfirmDue(due)
		if ctx.Err() == nil {
			slog.Warn("coord: 读取待答确认卡失败", "err", err)
		}
		return
	}
	for _, row := range rows {
		var p confirmParams
		_ = json.Unmarshal([]byte(row.Params), &p)
		switch {
		case p.Deadline == 0:
		case now >= p.Deadline:
			s.expireConfirmation(ctx, row)
		default:
			s.noteConfirmDue(p.Deadline)
		}
	}
}

// restoreConfirmations 把仍待答的确认卡重新挂到各自的对话上（控制面重启后）。动作已没有执行函数的卡（升级前留下的、
// 已删除工具的确认）不再挂出，直接过期；过了批准截止的同样直接过期。
func (s *Service) restoreConfirmations(ctx context.Context) {
	rows, err := s.st.Q.ListPendingAssistantConfirmations(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("coord: 读取待答确认卡失败", "err", err)
		}
		return
	}
	for _, row := range rows {
		if _, ok := s.confirmers[row.Action]; !ok && row.Action != actionGateReview {
			s.expireConfirmation(ctx, row)
			continue
		}
		var p confirmParams
		_ = json.Unmarshal([]byte(row.Params), &p)
		if p.Deadline != 0 && s.nowMs() >= p.Deadline {
			s.expireConfirmation(ctx, row)
			continue
		}
		s.noteConfirmDue(p.Deadline)
		if err := s.showConfirm(ctx, row); err != nil {
			slog.Warn("coord: 恢复确认卡失败", "confirmation", row.ID, "thread", row.ThreadID, "err", err)
		}
	}
}

// expireConfirmations 让超过 confirmTTL 仍未作答的确认卡过期：撤回卡片，并告知发起的对话。
func (s *Service) expireConfirmations(ctx context.Context) {
	rows, err := s.st.Q.ListExpiredAssistantConfirmations(ctx, s.cfg.Now().Add(-confirmTTL).UnixMilli())
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("coord: 读取过期确认卡失败", "err", err)
		}
		return
	}
	for _, row := range rows {
		s.expireConfirmation(ctx, row)
	}
}

// expireConfirmation 把一张待答的确认卡置 expired（CAS），撤回卡片并告知发起的对话。
func (s *Service) expireConfirmation(ctx context.Context, row db.AssistantConfirmation) {
	s.expireWithReason(ctx, row, apigen.ResolutionExpired)
}

func (s *Service) expireWithReason(ctx context.Context, row db.AssistantConfirmation, reason apigen.WsServerNotificationsResolvedReason) {
	now := s.nowMs()
	n, err := s.st.Q.DecideAssistantConfirmation(ctx, db.DecideAssistantConfirmationParams{State: confirmExpired, DecidedAt: &now, ID: row.ID})
	if err != nil || n == 0 {
		return
	}
	s.th.WithdrawUIWithReason(ctx, row.ThreadID, row.ID, reason)
	if reason == apigen.ResolutionNothingLeft {
		s.deliverConfirm(ctx, row, "expired: no completed to-dos left to clear. Do not request this again.", "")
		return
	}
	if row.Action == actionGateReview {
		s.gateExpired(ctx, row)
		return
	}
	s.deliverConfirm(ctx, row, "expired without an answer.", "")
}
