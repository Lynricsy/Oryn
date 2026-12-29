package coord

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M26：后台研究的发现进主线，以及「受限的一段」。来自外部内容（网页、邮件、日历）的发现与入站 Webhook 驱动的运行结果
// （M31；收件 restricted = 1）只投给 orbd 报回变体为 main_restricted 的主线 agent：只有只读工具与 tell_owner。是否受限
// 只认 threads.AgentVariant 报回的事实；该投递的回合结束后主线下一次启动恢复完整工具表。

// 受限一段的固定值。
const (
	// mainModeRetry 是等主线 agent 换成目标变体时的重查间隔。
	mainModeRetry = 5 * time.Second
	// mainRestrictMax 是受限投递的保险：超过这么久仍没有回合结束，撤回还在排队的消息、收件回到待投。
	mainRestrictMax = 30 * time.Minute
	// inboxScan 是一次 flushInbox 读出的待投收件上限（按连续的组切分）。
	inboxScan = 200
	// inboxTagPrefix 是受限投递的标签前缀。
	inboxTagPrefix = "inr_"
	// proactiveTagPrefix 是不受限的主动收件投递的标签前缀（M55：投递关口据此认出主动回合）。
	proactiveTagPrefix = "inp_"
)

// researchHeader 是研究发现的自动消息头行（Web 的 parseOrynHeader 认它）。
const researchHeader = "[Oryn research findings · automatic]"

// restrictedMainTools 是受限的一段里主线可用的宿主工具（只读加 tell_owner）。
var restrictedMainTools = map[string]bool{
	ToolListThreads: true, ToolReadThread: true, ToolListSchedules: true, ToolListProjects: true, ToolGetStats: true,
	ToolListFiles: true, ToolSearchHistory: true, ToolRecallMemory: true, ToolRecallEngineering: true, ToolTellOwner: true,
	ToolItemList: true,
}

// mainRestrictedNote 接在受限主线的系统提示词末尾。
const mainRestrictedNote = `## Limited turn

This episode handles content that came from outside: findings from web pages, mail or calendar, or results of runs started by an inbound webhook or by a GitHub event from someone without write access. Only read tools and tell_owner are available: you cannot start threads, send messages, use the computer, browse or change anything. Tell the owner what you found with tell_owner, or say nothing if it is not worth their attention. If they want action they will reply, and the full tools return with their next message.`

// mainRestrict 是一条主线受限一段的状态（s.mu 保护）：want 为真时主线下一次启动取受限的 Profile；inflight 是已投出、回合
// 还没结束的受限投递（键 = 标签去掉前缀）。每个 Bot 一份（M44）。
type mainRestrict struct {
	want     bool
	inflight map[string]*restrictedSend
}

type restrictedSend struct {
	cancel func() bool
	rows   []string
	since  time.Time
	// recapRun 非空表示这笔投递是一次每日回顾（M54）：这一回合放行 post_recap、不放行 tell_owner。
	recapRun string
	// M55：proactive 为真表示这组收件是主人没要求的（这一回合说的话算主动）；kind 是收件种类（research 等）；sources 是
	// 各行的来源 id（研究运行 id 等），写进 tell_owner 结果的触发来源。
	proactive bool
	kind      string
	sources   []string
}

// mainRestricted 报告主线 threadID 下一次启动是否取受限的 Profile。
func (s *Service) mainRestricted(threadID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	bm := s.mainOfLocked(threadID)
	return bm != nil && (bm.restrict.want || len(bm.restrict.inflight) > 0)
}

// beginOwnerDelivery 与 sendRestricted 在同一把锁下争取下一次启动的模式。只登记，不持锁读库、投递或等应答。
// 交接结束后，发送队列里还没读到的消息接替占位。非主线不切换变体。
func (s *Service) beginOwnerDelivery(ctx context.Context, threadID string) (*botMain, bool) {
	s.mu.Lock()
	bm := s.mainOfLocked(threadID)
	s.mu.Unlock()
	if bm == nil {
		return nil, true
	}
	bm.sendMu.Lock()
	bm.ownerHandoffs++
	bm.sendMu.Unlock()
	restricted := s.mainRestricted(threadID)
	v, known := s.th.AgentVariant(ctx, threadID)
	switch {
	case !known && !s.th.AgentCold(ctx, threadID):
		// 消息还没交给 Deliver，启动守护看不见它。断流或启动失败后不能只靠轮询等下一条消息。
		s.th.WakeForDelivery(ctx, threadID)
	case restricted:
		// 正在切换或处理受限收件，不能抢在它前面投递。
	case known && v == research.VariantMainRestricted:
		s.th.RefreshAgentTo(ctx, threadID, "")
	default:
		return bm, true
	}
	bm.endOwnerDelivery()
	select {
	case s.ownerBlocked <- struct{}{}:
	default:
	}
	return nil, false
}

func (bm *botMain) endOwnerDelivery() {
	if bm != nil {
		bm.sendMu.Lock()
		bm.ownerHandoffs--
		bm.sendMu.Unlock()
	}
}

// restrictProfile 把主线的完整 Profile 收窄成受限的一段：只留放行表里的工具，不联网、没有 MCP 凭据。withRecap 为真（有
// 待投或在途的每日回顾）时另带 post_recap 与回顾说明（M54）。
func restrictProfile(prof threads.AgentProfile, withRecap bool) threads.AgentProfile {
	tools := make([]apigen.OmpFrame, 0, len(restrictedMainTools)+1)
	for _, def := range prof.Tools {
		if name, _ := def["name"].(string); restrictedMainTools[name] {
			tools = append(tools, def)
		}
	}
	if withRecap {
		tools = append(tools, postRecapDef())
	}
	prof.Tools = tools
	prof.Web, prof.MCPToken = false, ""
	prof.Variant = research.VariantMainRestricted
	prof.SystemPrompt += "\n\n" + mainRestrictedNote
	if withRecap {
		prof.SystemPrompt += "\n\n" + mainRecapNote
	}
	return prof
}

// restrictedToolGate 拒绝受限主线调用放行表之外的宿主工具（agent 的工具表本就没有它们；这里是第二道闸）。每日回顾的
// 那一回合（M54）放行 post_recap、不放行 tell_owner；其余回合不放行 post_recap。
func (s *Service) restrictedToolGate(c threads.HostToolCall) error {
	if c.Variant != research.VariantMainRestricted {
		return nil
	}
	if c.Name == ToolPostRecap || c.Name == ToolTellOwner {
		_, recapTurn := s.recapTurn(c.ThreadID, c.TurnTag)
		switch {
		case c.Name == ToolPostRecap && !recapTurn:
			return errf(CodeNotAvailable, "post_recap is only available in a daily recap turn")
		case c.Name == ToolTellOwner && recapTurn:
			return errf(CodeNotAvailable, "this is a daily recap turn: post the recap with post_recap instead")
		}
		return nil
	}
	if !restrictedMainTools[c.Name] {
		return errf(CodeNotAvailable, "%s is not available in this turn; it returns with the owner's next message", c.Name)
	}
	return nil
}

// PostFinding 实现 research.Host：把一条发现写进主 Bot 的主线收件（M44：研究话题本期不按 Bot 分，发现一律交给主 Bot；
// 不截断：字段长度由研究服务保证）。
func (s *Service) PostFinding(ctx context.Context, f research.Finding) {
	body, err := json.Marshal(f)
	if err != nil {
		slog.Warn("coord: 编码研究发现失败", "run", f.RunID, "err", err)
		return
	}
	var restricted, proactive int64
	if f.Restricted {
		restricted = 1
	}
	if f.Proactive {
		proactive = 1
	}
	p := db.InsertAssistantInboxParams{
		ID: ids.New("inb"), Kind: "research", SourceID: f.RunID, SourceName: f.Title, ThreadID: f.ThreadID,
		Outcome: "finding", Body: string(body), CreatedAt: s.nowMs(), Restricted: restricted, Proactive: proactive,
	}
	if err := s.st.Q.InsertAssistantInbox(ctx, p); err != nil {
		slog.Warn("coord: 写入研究发现失败", "run", f.RunID, "err", err)
		return
	}
	s.armInbox(bots.PrimaryID)
}

// inboxGroup 是待投收件里一段连续的同类行（受限与否、主动与否、渲染格式 kind 都相同）。
type inboxGroup struct {
	restricted bool
	// proactive 为真表示这组是主人没要求的（M55）。
	proactive bool
	// kind 是渲染格式：research（研究发现）、inboxSuggestion（主人开始的建议，每条单独一组）、空 = 运行结果。
	kind string
	rows []db.AssistantInbox
}

// inboxFormat 返回一行收件的渲染格式（inboxGroup.kind）。
func inboxFormat(r db.AssistantInbox) string {
	switch r.Kind {
	case "research", inboxSuggestion, inboxRecap:
		return r.Kind
	}
	return ""
}

// groupInbox 把待投收件按 (restricted, proactive, 渲染格式) 切成连续的组，每组至多 inboxBatch 条；建议每条单独一组（各自一条自动消息，
// 首行带它自己的标题）。
func groupInbox(rows []db.AssistantInbox) []inboxGroup {
	var out []inboxGroup
	for _, r := range rows {
		restricted, proactive, kind := r.Restricted == 1, r.Proactive == 1, inboxFormat(r)
		if n := len(out); n > 0 && kind != inboxSuggestion && kind != inboxRecap && out[n-1].restricted == restricted &&
			out[n-1].proactive == proactive && out[n-1].kind == kind && len(out[n-1].rows) < inboxBatch {
			out[n-1].rows = append(out[n-1].rows, r)
			continue
		}
		out = append(out, inboxGroup{restricted: restricted, proactive: proactive, kind: kind, rows: []db.AssistantInbox{r}})
	}
	return out
}

// researchText 把一组研究发现拼成一条自动消息；解不出的行标为已投递并跳过（返回空串表示整组都解不出）。
func (s *Service) researchText(ctx context.Context, g *inboxGroup) string {
	items := make([]json.RawMessage, 0, len(g.rows))
	kept := g.rows[:0]
	for _, r := range g.rows {
		if !json.Valid([]byte(r.Body)) {
			slog.Warn("coord: 研究发现不是合法 JSON，丢弃", "inbox", r.ID)
			s.markInbox(ctx, []db.AssistantInbox{r})
			continue
		}
		items = append(items, s.lateFinding(r))
		kept = append(kept, r)
	}
	g.rows = kept
	if len(items) == 0 {
		return ""
	}
	return fmt.Sprintf("%s %d finding(s).\n", researchHeader, len(items)) + wrapUntrusted("", map[string]any{"findings": items})
}

// markInbox 把收件标为已投递。
func (s *Service) markInbox(ctx context.Context, rows []db.AssistantInbox) {
	now := s.nowMs()
	for _, r := range rows {
		if err := s.st.Q.MarkAssistantInboxDelivered(ctx, db.MarkAssistantInboxDeliveredParams{DeliveredAt: &now, ID: r.ID}); err != nil {
			slog.Warn("coord: 标记主线收件已投递失败", "inbox", r.ID, "err", err)
		}
	}
}

// sendRestricted 把一组受限收件投给 Bot 受限的主线 agent（agent 接受后才标为已投递，见 inboxAck）。先占位（此后任何一次
// 启动取到的都是受限 Profile），再看 orbd 报回的变体：不是 main_restricted 就让主线在静止后重启、排一次重查，本次不投。
// 调用方持 bm.sendMu、不持 s.mu。
func (s *Service) sendRestricted(ctx context.Context, bm *botMain, mainID string, rows []db.AssistantInbox, text string) bool {
	// Deliver 返回时可能只是排队，甚至上一次 orynd 退出前就已排好。不能让尚未写出的消息跟着冷启动切到受限变体。
	if bm.ownerHandoffs > 0 || s.th.HasPendingKept(ctx, mainID) {
		s.retryModeLater(bm)
		return false
	}
	key := ids.New("inr")
	rowIDs := make([]string, len(rows))
	for i, r := range rows {
		rowIDs[i] = r.ID
	}
	s.mu.Lock()
	bm.restrict.want = true
	if bm.restrict.inflight == nil {
		bm.restrict.inflight = map[string]*restrictedSend{}
	}
	send := &restrictedSend{rows: rowIDs, since: s.cfg.Now(), proactive: rows[0].Proactive == 1, kind: rows[0].Kind, sources: inboxSources(rows)}
	if len(rows) == 1 && rows[0].Kind == inboxRecap && rows[0].Outcome == recapOutcome {
		send.recapRun = rows[0].SourceID
	}
	bm.restrict.inflight[key] = send
	s.mu.Unlock()

	if v, known := s.th.AgentVariant(ctx, mainID); !known || v != research.VariantMainRestricted {
		s.dropRestricted(bm, key)
		s.th.RefreshAgentTo(ctx, mainID, research.VariantMainRestricted)
		if err := s.th.KeepWarm(ctx, mainID); err == nil {
			s.retryModeLater(bm)
		} else {
			slog.Info("coord: 主线暂不能以受限方式启动，稍后重试", "bot", bm.botID, "err", err)
		}
		return false
	}
	bm.markSending(rows, true)
	cancel, err := s.th.Deliver(ctx, mainID, threads.AutoMessage{Text: text, Tag: inboxTagPrefix + key}, s.inboxAck(bm, mainID, rows, text))
	if err != nil {
		bm.markSending(rows, false)
		slog.Info("coord: 受限收件投递失败，稍后重试", "bot", bm.botID, "pending", len(rows), "err", err)
		s.dropRestricted(bm, key)
		return false
	}
	s.mu.Lock()
	if p := bm.restrict.inflight[key]; p != nil {
		p.cancel = cancel
	}
	s.mu.Unlock()
	return true
}

// inboxSources 返回一组收件各行的来源 id。
func inboxSources(rows []db.AssistantInbox) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.SourceID
	}
	return out
}

// dropRestricted 删掉一个占位（不改 want）。
func (s *Service) dropRestricted(bm *botMain, key string) {
	s.mu.Lock()
	delete(bm.restrict.inflight, key)
	s.mu.Unlock()
}

// retryModeLater 在 mainModeRetry 之后重跑一次这个 Bot 的 flushBotInbox（已排过则不重排）。
func (s *Service) retryModeLater(bm *botMain) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if bm.inbox.retry != nil {
		return
	}
	bm.inbox.retry = s.cfg.AfterFunc(mainModeRetry, func() {
		s.mu.Lock()
		bm.inbox.retry = nil
		s.mu.Unlock()
		s.flushBotInbox(context.Background(), bm)
	})
}

// restrictedTurnEnded 处理受限投递的回合终态（Observer 回调，持线程锁：只改 s.mu 下的状态并起 goroutine）。
func (s *Service) restrictedTurnEnded(ev threads.TurnEvent) {
	key := strings.TrimPrefix(ev.Tag, inboxTagPrefix)
	s.mu.Lock()
	bm := s.mainOfLocked(ev.ThreadID)
	if bm == nil {
		s.mu.Unlock()
		return
	}
	p, ok := bm.restrict.inflight[key]
	if !ok {
		s.mu.Unlock()
		return
	}
	delete(bm.restrict.inflight, key)
	if p.recapRun != "" {
		go s.finishRecapTurn(context.Background(), p.recapRun, ev)
	}
	ended := len(bm.restrict.inflight) == 0
	if ended {
		bm.restrict.want = false
	}
	s.mu.Unlock()
	if ended {
		go func() {
			ctx := context.Background()
			s.resetMainMode(ctx, ev.ThreadID)
			s.flushBotInbox(ctx, bm)
		}()
	}
}

// resetMainMode 让仍是受限变体的主线 agent 在静止后停掉：下一次启动恢复完整工具表。不持 s.mu 调用。
func (s *Service) resetMainMode(ctx context.Context, mainID string) {
	if mainID == "" {
		return
	}
	if v, known := s.th.AgentVariant(ctx, mainID); known && v == research.VariantMainRestricted {
		s.th.RefreshAgent(ctx, mainID)
	}
}

// expireRestricted 是受限投递的保险（retryInbox 调用）：每个 Bot 超过 mainRestrictMax 的占位先撤回还在排队的消息（撤回
// 成功时收件不再等应答，下次 flushBotInbox 重投），再删除；占位因此清空时复位。
func (s *Service) expireRestricted(ctx context.Context) {
	for _, id := range s.knownBots() {
		s.expireBotRestricted(ctx, s.botMain(id))
	}
}

func (s *Service) expireBotRestricted(ctx context.Context, bm *botMain) {
	cutoff := s.cfg.Now().Add(-mainRestrictMax)
	s.mu.Lock()
	var old []*restrictedSend
	for k, p := range bm.restrict.inflight {
		if p.since.Before(cutoff) {
			old = append(old, p)
			delete(bm.restrict.inflight, k)
		}
	}
	ended := len(old) > 0 && len(bm.restrict.inflight) == 0
	if ended {
		bm.restrict.want = false
	}
	mainID := bm.mainID
	s.mu.Unlock()
	for _, p := range old {
		slog.Warn("coord: 受限投递超时仍没有回合结束", "bot", bm.botID, "rows", len(p.rows))
		if p.cancel == nil || !p.cancel() {
			continue
		}
		bm.sendMu.Lock()
		for _, id := range p.rows {
			delete(bm.inbox.sending, id)
		}
		bm.sendMu.Unlock()
	}
	if ended {
		s.resetMainMode(ctx, mainID)
	}
}
