package coord

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/workitems"
)

// 主人改事项后通知 Bot（M49 C3）：主人的每次写入（字段、状态、评论、链接、新建）在事件上记 mail = owed，同一次写入
// （同一个 action）合成一条首行为 itemMailHeader 的自动消息投进所属 Bot 的主线，标签 itm_<action>；agent 接受后改
// sent，投递失败或被拒按 attempts / next_at 退避重投（照 M40 thread_reports），挂在每分钟的收件维护周期上。这条消息开启
// 的回合是自动回合（markMainAutoTurn）：不计入一段的回合数、不做承诺核查。受限的一段（M26）在跑时不投，等它结束。

// itemMailHeader 是通知的首行开头（Web 的 parseOrynMessage 认它）。
const itemMailHeader = "[Oryn item · automatic]"

// itemMailTagPrefix 是通知的投递标签前缀。
const itemMailTagPrefix = "itm_"

// itemMailScan 是一次读出的待投事件上限。
const itemMailScan = 200

// itemMailState 是本进程已交给线程服务、还没等到应答的通知（键 = action），itemMailMu 保护。
type itemMailState struct {
	sending map[int64]bool
}

// kickItemMail 在主人写入之后立刻试投一次（不阻塞调用方）。
func (s *Service) kickItemMail() {
	go s.flushItemMail(context.Background())
}

// flushItemMail 投递到期的待投通知：按 action 分组，每组一条。
func (s *Service) flushItemMail(ctx context.Context) {
	if s.items == nil {
		return
	}
	s.itemMailMu.Lock()
	defer s.itemMailMu.Unlock()
	now := s.nowMs()
	rows, err := s.st.Q.ListDueWorkItemMail(ctx, db.ListDueWorkItemMailParams{Now: &now, Lim: itemMailScan})
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("coord: 读取待投的事项通知失败", "err", err)
		}
		return
	}
	for start := 0; start < len(rows); {
		end := start + 1
		for end < len(rows) && rows[end].Action == rows[start].Action {
			end++
		}
		s.sendItemMail(ctx, rows[start:end])
		start = end
	}
}

// sendItemMail 投递一次写入的通知。调用方持 itemMailMu。
func (s *Service) sendItemMail(ctx context.Context, rows []db.ListDueWorkItemMailRow) {
	action := rows[0].Action
	if s.itemMail.sending[action] {
		return
	}
	botID := rows[0].BotID
	if b, err := s.st.Q.GetBot(ctx, botID); err != nil || b.ArchivedAt != nil {
		slog.Info("coord: 事项所属的 Bot 不在或已归档，丢弃通知", "bot", botID, "action", action, "err", err)
		s.markItemMail(ctx, action)
		return
	}
	main, err := s.EnsureMain(ctx, botID)
	if err != nil {
		slog.Info("coord: 主线暂不可用，事项通知稍后重试", "bot", botID, "err", err)
		return
	}
	if s.mainRestricted(main.ID) {
		return // 受限的一段在跑：等它结束（每分钟重查）
	}
	if v, known := s.th.AgentVariant(ctx, main.ID); known && v == research.VariantMainRestricted {
		return
	}
	it, err := s.st.Q.GetWorkItem(ctx, rows[0].ItemID)
	if err != nil {
		slog.Warn("coord: 读取事项失败，通知稍后重试", "item", rows[0].ItemID, "err", err)
		return
	}
	text := itemMailText(it, action, rows)
	if s.itemMail.sending == nil {
		s.itemMail.sending = map[int64]bool{}
	}
	s.itemMail.sending[action] = true
	attempts := rows[0].Attempts
	s.markMainAutoTurn(main.ID)
	tag := itemMailTagPrefix + strconv.FormatInt(action, 10)
	ack := func(err error) {
		// ack 在线程锁下调用：库操作放到别的 goroutine
		go s.itemMailAcked(context.Background(), main.ID, action, attempts, text, handedOver(err))
	}
	if _, err := s.autoDeliverFn(ctx, main.ID, threads.AutoMessage{Text: text, Tag: tag, Key: "item_" + tag, Kept: s.itemMailCopy(it, s.st.OwnerEnglish(ctx)), OwnerRefs: true}, ack); err != nil {
		s.clearMainAutoTurn(main.ID)
		delete(s.itemMail.sending, action)
		slog.Info("coord: 事项通知投递失败，稍后重试", "bot", botID, "action", action, "err", err)
		s.deferItemMail(ctx, action, attempts)
	}
}

// itemMailCopy 是事项通知没法确认送达时留给主人的副本。
func (s *Service) itemMailCopy(it db.WorkItem, en bool) string {
	if en {
		return fmt.Sprintf("A change to item #%d \"%s\" was not confirmed as delivered to the assistant: %s", it.Number, it.Title, strings.TrimSuffix(s.cfg.PublicURL, "/")+itemURL(it.Number))
	}
	return fmt.Sprintf("事项 #%d「%s」的改动没有确认送到助手：%s", it.Number, it.Title, strings.TrimSuffix(s.cfg.PublicURL, "/")+itemURL(it.Number))
}

// itemMailAcked 处理通知的应答：接受则记 sent，拒收则退避重投。
func (s *Service) itemMailAcked(ctx context.Context, mainID string, action, attempts int64, text string, err error) {
	s.itemMailMu.Lock()
	delete(s.itemMail.sending, action)
	if err == nil {
		s.markItemMail(ctx, action)
	} else {
		slog.Info("coord: 主线未接受事项通知，稍后重试", "action", action, "err", err)
		s.deferItemMail(ctx, action, attempts)
	}
	s.itemMailMu.Unlock()
	if err == nil && s.sentItemMail != nil {
		s.sentItemMail(mainID, text)
	}
}

func (s *Service) markItemMail(ctx context.Context, action int64) {
	if err := s.st.Q.MarkWorkItemMailSent(context.WithoutCancel(ctx), action); err != nil {
		slog.Warn("coord: 记录事项通知已投递失败", "action", action, "err", err)
	}
}

// deferItemMail 记一次失败：next_at = now + min(5m, 10s·2^attempts)；第 reportMaxAttempts 次失败后丢弃（记为已投）。
func (s *Service) deferItemMail(ctx context.Context, action, attempts int64) {
	if attempts+1 >= reportMaxAttempts {
		slog.Info("coord: 事项通知多次投递失败，丢弃", "action", action)
		s.markItemMail(ctx, action)
		return
	}
	wait := reportBackoffMax
	if attempts < 5 {
		wait = min(reportBackoffMax, reportBackoffBase<<attempts)
	}
	next := s.cfg.Now().Add(wait).UnixMilli()
	if err := s.st.Q.DeferWorkItemMail(context.WithoutCancel(ctx), db.DeferWorkItemMailParams{NextAt: &next, Action: action}); err != nil {
		slog.Warn("coord: 记录事项通知重投时间失败", "action", action, "err", err)
	}
}

// itemMailChange 是通知里的一条改动。
type itemMailChange map[string]any

// itemMailText 是通知正文：首行只有事项编号与代号（at-least-once 投递时识别重复），事项与改动在 JSON 代码块里——
// JSON 转义了换行与尖括号，评论伪造不出 Oryn 的首行或别的指令。主人的评论是主人的话；标题可能引用了外部文字。
// 密钥引用也只在主人的评论与刚新建的事项里生效：其余字段 Bot 也能写。
func itemMailText(it db.WorkItem, action int64, rows []db.ListDueWorkItemMailRow) string {
	changes := make([]itemMailChange, 0, len(rows))
	for _, r := range rows {
		data := r.Data
		if r.Kind != workitems.EventCommented {
			data = secrets.InertMentions(data)
		}
		c := itemMailChange{}
		_ = json.Unmarshal([]byte(data), &c)
		c["kind"] = r.Kind
		changes = append(changes, c)
	}
	verb := "changed"
	if len(rows) > 0 && rows[0].Kind == workitems.EventMade {
		verb = "created"
	} else {
		it.Title, it.DoneMeans = secrets.InertMentions(it.Title), secrets.InertMentions(it.DoneMeans)
	}
	item := map[string]any{"number": it.Number, "title": it.Title, "status": it.Status, "version": it.Version, "url": itemURL(it.Number)}
	if it.DoneMeans != "" {
		item["doneMeans"] = truncRunes(it.DoneMeans, 2000)
	}
	if it.WaitNote != nil {
		item["waitNote"] = secrets.InertMentions(*it.WaitNote)
	}
	body, err := json.MarshalIndent(map[string]any{"item": item, "changes": changes}, "", "  ")
	if err != nil {
		body = []byte("{}")
	}
	return fmt.Sprintf("%s The owner %s item #%d (%s%d).\n```json\n%s\n```\n", itemMailHeader, verb, it.Number, itemMailTagPrefix, action, body) +
		"Comments in changes are the owner's own words. Act on them as the owner asks; answer on the item with item_update (comment) and tell the owner only what they would want to hear."
}
