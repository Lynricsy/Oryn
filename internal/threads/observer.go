package threads

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// Observer 接收通知所需的线程事件（由 internal/notify 实现，M5 计划 3.1）。
// 回调在持有线程锁时同步调用：实现方只可入队，不得回调 Service。
type Observer interface {
	// StateChanged 在线程状态确实变化后调用。
	StateChanged(ev StateEvent)
	// InputRequested 在新的待答请求进入实时缓冲时调用（已存在的请求重复到达不再调用）。
	InputRequested(ev InputEvent)
	// InputResolved 在待答请求被作答 / 取消 / 随实时缓冲重置消失时调用；计划提案的 requestID 为 "plan"。
	InputResolved(threadID, requestID string)
	// Seen 在用户与线程交互时调用（focus、cmd、ui.response）：热路径，实现须 O(1)。
	Seen(threadID string)
	// TurnEnded 在一次带标签的自动化投递（AutoMessage.Tag / CreateParams.Tag）得到终态时调用（契约 C1）。
	TurnEnded(ev TurnEvent)
	// EntriesAppended 在一批条目（entries.append，含 fork 后补入的暂存文件、reset_done 的改写）提交入库之后调用，
	// 每批一次（契约 C1.7）。没有标签关联的投递据此重查 RecoveredOutcomeMatch。
	EntriesAppended(threadID string)
}

// TitleObserver 是 Observer 的可选扩展：线程自动标题写入库后调用，供 notify 立即唤醒正在等标题的完成通知。
type TitleObserver interface {
	TitleUpdated(threadID string)
}

// UserMessage 是一条刚入库的 user 消息：主会话文件里新写入、落在活动分支上的 role = user 条目（reset 重发的旧条目、
// 写在活动分支之外的条目与子 agent 转录都不算）。Text 是 text 块以 "\n" 连接的原文（含控制面代发的 `[Oryn ` 前缀与
// 末尾的附件块，由消费方按自己的口径过滤）；Images 是内联图片块数；TS 是消息时间（毫秒）。
type UserMessage struct {
	Seq    int64
	TS     int64
	Text   string
	Images int
}

// MessageObserver 是 Observer 的可选扩展：一批条目提交入库后，把其中的 UserMessage 按入库顺序交给接收方（M47 输入框的
// 习惯学习）。与其它回调一样在持有线程锁时同步调用：实现方只可入队，不得回调 Service。
type MessageObserver interface {
	UserMessagesAppended(threadID string, msgs []UserMessage)
}

// appendUserMessage 解析一条 user 条目并追加到 msgs；turnTS 为 0 时回落条目时间，再回落 now。解析失败的跳过。
func appendUserMessage(msgs []UserMessage, e Entry, turnTS, now int64) []UserMessage {
	m, ok := transcript.ParseMessage(transcript.Entry{Seq: e.Seq, File: e.File, EntryID: e.EntryID, Type: e.Type, Payload: e.Payload})
	if !ok || m.Role != "user" {
		return msgs
	}
	ts := turnTS
	if ts == 0 && e.TS != nil {
		ts = *e.TS
	}
	if ts == 0 {
		ts = now
	}
	return append(msgs, UserMessage{Seq: e.Seq, TS: ts, Text: m.Text, Images: m.Images})
}

// StateEvent 是一次线程状态变化。Reason 只在 State == error 时可能非空（所在 orb 失败的原因，或 agent 没能启动的原因）。
type StateEvent struct {
	ThreadID, Prev, State, Reason string
	// PromptError 为真表示 State == error 的原因只是 prompt_result 报错（线程未失败、orb 不是 failed、
	// agent 重启未耗尽）：带标签投递的消费方据此等待 TurnEnded（契约 C1）。
	PromptError bool
	// Quiet 为真表示离开 working 不算有话要说：工作线程的自动化回合以 [SILENT] 收尾，或这是主线（M41：只经 tell_owner 说话）。
	// 不置未读、不发完成通知（State == error 时恒假）。
	Quiet bool
	// Auto 为真表示这段活动里下发的消息全是自动化投递（没有主人亲自发的消息，也没有主人在提问卡上的回答）。
	Auto bool
	// CardsOnly 为真表示 State == awaiting_input 只因控制面确认卡（cfm_：M19 确认卡、M42 守门人卡）：它们不阻塞 agent，
	// agent 已不在回合里。由 working 转入这样的 awaiting_input 与转入 idle 一样是回合结束（见 Settled）。
	CardsOnly bool
	// OriginBot 是派出这条线程的 Bot（threads.origin_bot_id，M48）；空 = 没有 Bot 来源。
	OriginBot string
	// AdvisorWait 为真表示本轮已结束但还有 advisor 没表态（见 advisor.go）：完成通知应等到 AdvisorObserver.AdvisorsSettled。
	AdvisorWait bool
}

// Settled 报告这次变化是否是一个回合结束后回到静止：由 working 转入 idle，或转入只剩控制面确认卡的 awaiting_input（M42）。
// 转入 error、或转入 agent 自己的待答请求 / 视图阻塞作答 / 计划提案造成的 awaiting_input 不算，消费方按需另判。
func (ev StateEvent) Settled() bool {
	return ev.Prev == StateWorking && (ev.State == StateIdle || ev.State == StateAwaitingInput && ev.CardsOnly)
}

// InputEvent 是一个新的待答请求。
type InputEvent struct {
	ThreadID, RequestID string
	// Frame 是 extension_ui_request 或 plan_proposal 帧。
	Frame json.RawMessage
	Plan  bool
	// Ask 为真时请求来自正在执行的 ask 工具（表单与调用参数逐字一致），不是扩展或审批弹出的对话框。
	Ask bool
}

// PlanRequestID 是计划提案在 Observer 回调里的请求 id。
const PlanRequestID = "plan"

// observerList 把事件按注册顺序交给全部接收方（空列表 = 丢弃）。
type observerList []Observer

func (l observerList) StateChanged(ev StateEvent) {
	for _, o := range l {
		o.StateChanged(ev)
	}
}

func (l observerList) InputRequested(ev InputEvent) {
	for _, o := range l {
		o.InputRequested(ev)
	}
}

// 不重发 InputRequested：协调者已经收到过这次提问。
func (s *Service) askRecognizedLocked(t *thread, id string) {
	if _, host := t.hostUI[id]; host {
		return
	}
	ev := InputEvent{ThreadID: t.id, RequestID: id, Frame: t.live.pendingUI[id].frame, Ask: true}
	for _, o := range *s.obs.Load() {
		if a, ok := o.(interface{ AskRecognized(InputEvent) }); ok {
			a.AskRecognized(ev)
		}
	}
}

func (l observerList) InputResolved(threadID, requestID string) {
	l.inputResolved(threadID, requestID, "")
}

func (l observerList) inputResolved(threadID, requestID string, reason apigen.WsServerNotificationsResolvedReason) {
	for _, o := range l {
		if r, ok := o.(interface {
			InputResolvedWithReason(string, string, apigen.WsServerNotificationsResolvedReason)
		}); ok {
			r.InputResolvedWithReason(threadID, requestID, reason)
		} else {
			o.InputResolved(threadID, requestID)
		}
	}
}

func (l observerList) Seen(threadID string) {
	for _, o := range l {
		o.Seen(threadID)
	}
}

func (l observerList) TurnEnded(ev TurnEvent) {
	for _, o := range l {
		o.TurnEnded(ev)
	}
}

func (l observerList) EntriesAppended(threadID string) {
	for _, o := range l {
		o.EntriesAppended(threadID)
	}
}

func (l observerList) TitleUpdated(threadID string) {
	for _, o := range l {
		if to, ok := o.(TitleObserver); ok {
			to.TitleUpdated(threadID)
		}
	}
}

func (l observerList) UserMessagesAppended(threadID string, msgs []UserMessage) {
	for _, o := range l {
		if mo, ok := o.(MessageObserver); ok {
			mo.UserMessagesAppended(threadID, msgs)
		}
	}
}

func (l observerList) AdvisorsSettled(threadID string) {
	for _, o := range l {
		if ao, ok := o.(AdvisorObserver); ok {
			ao.AdvisorsSettled(threadID)
		}
	}
}

func notifyTitle(o Observer, threadID string) {
	if to, ok := o.(TitleObserver); ok {
		to.TitleUpdated(threadID)
	}
}

// SideFilesObserver 是 Observer 的可选扩展：agent 在回合之外写了会话的附属文件（旁问记录）时调用，供 keep 留存。
type SideFilesObserver interface {
	SideFilesChanged(threadID string)
}

func (l observerList) SideFilesChanged(threadID string) {
	for _, o := range l {
		notifySideFiles(o, threadID)
	}
}

func notifySideFiles(o Observer, threadID string) {
	if so, ok := o.(SideFilesObserver); ok {
		so.SideFilesChanged(threadID)
	}
}

// AdvisorObserver 是 Observer 的可选扩展：AdvisorWait 的线程在本轮的 advisor 全部表态（或查询失败）时调用。
// 与其它回调一样在持有线程锁时同步调用：实现方只可入队，不得回调 Service。
type AdvisorObserver interface {
	AdvisorsSettled(threadID string)
}

// ReadyObserver 是 Observer 的可选扩展：agent 就绪（启动完、重启完或重新连上）、排队的命令已下发时调用。
// 与其它回调一样在持有线程锁时同步调用：实现方只可入队，不得回调 Service。
type ReadyObserver interface {
	AgentReady(threadID string)
}

func (l observerList) AgentReady(threadID string) {
	for _, o := range l {
		notifyAgentReady(o, threadID)
	}
}

func notifyAgentReady(o Observer, threadID string) {
	if ro, ok := o.(ReadyObserver); ok {
		ro.AgentReady(threadID)
	}
}

// SettleObserver 是 Observer 的可选扩展：会话真正静止时调用。它晚于转入 idle 的 StateChanged：那时会话还在收尾，TurnSettled 仍为假。
// 与其它回调一样在持有线程锁时同步调用：实现方只可入队，不得回调 Service。
type SettleObserver interface {
	SessionSettled(threadID string)
}

func (l observerList) SessionSettled(threadID string) {
	for _, o := range l {
		notifySessionSettled(o, threadID)
	}
}

func notifySessionSettled(o Observer, threadID string) {
	if so, ok := o.(SettleObserver); ok {
		so.SessionSettled(threadID)
	}
}

// SupplementObserver 是 Observer 的可选扩展：带标签的投递已经结算（TurnEnded），之后顾问又让 agent 补充了一段。ev 的正文只有补充的
// 部分。结算不因此重做，接收方只把补充转达出去。与其它回调一样在持有线程锁时同步调用：实现方只可入队，不得回调 Service。
type SupplementObserver interface {
	TurnSupplemented(ev TurnEvent)
}

func (l observerList) TurnSupplemented(ev TurnEvent) {
	for _, o := range l {
		notifySupplement(o, ev)
	}
}

func notifySupplement(o Observer, ev TurnEvent) {
	if so, ok := o.(SupplementObserver); ok {
		so.TurnSupplemented(ev)
	}
}

func notifyAdvisorsSettled(o Observer, threadID string) {
	if ao, ok := o.(AdvisorObserver); ok {
		ao.AdvisorsSettled(threadID)
	}
}

// AddObserver 追加一个状态事件接收方（notify、定时、协调各一个）。每个事件按注册顺序同步交给全部接收方；
// 接收方不关心的回调留空实现。须在服务对外可用之前调用。
func (s *Service) AddObserver(o Observer) {
	s.obsMu.Lock()
	defer s.obsMu.Unlock()
	next := append(slices.Clone(*s.obs.Load()), o)
	s.obs.Store(&next)
}

func (s *Service) observer() Observer { return *s.obs.Load() }

// Publish 取线程锁后推送该线程的 index.patch（分享增删后刷新 Thread.publicShares 用）。
func (s *Service) Publish(ctx context.Context, threadID string) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return
	}
	t.mu.Lock()
	s.publish(ctx, t.id)
	t.mu.Unlock()
}

// resetLiveLocked 是 agent 进程寿命结束（退出、orb 删除、fork 重开）时的实时缓冲丢弃，连同旧进程的后台任务标志与
// get_state 快照（Live.ProcessEnded），并对随之消失的待答请求与计划提案（含 gap 后尚未核对的）逐个发 InputResolved。
// 控制面发起的待答请求（hostUI）不随之消失：立即放回实时缓冲，不发 InputResolved。调用方持有 t.mu。
func (s *Service) resetLiveLocked(t *thread) {
	s.failAnswersLocked(t)
	ids := t.live.PendingUIIDs()
	if t.live.PlanProposal != nil {
		ids = append(ids, PlanRequestID)
	}
	t.live.ProcessEnded()
	t.cutIns = nil // 排队区随进程消失
	if s.syncSubagentsLocked(t) {
		s.publish(s.ctx, t.id)
	}
	for id := range t.gapUI {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	t.gapUI = nil
	s.reapplyHostUILocked(t)
	o := s.observer()
	for _, id := range ids {
		if _, ok := t.hostUI[id]; !ok {
			if !t.answered.unsure(id) { // 写出过没确认的作答：agent 退出前可能已经照做
				t.answered.end(id)
			}
			o.InputResolved(t.id, id)
		}
	}
}

// suspendLiveLocked 是 agent 流丢帧（onFramesLost）时的实时缓冲丢弃：仍待答的请求只记入 gapUI、不发 InputResolved——同一进程会在新流上
// 重放它们，提前解决会让通知被标为已处理、重放后又生成一条。hostUI 不经 agent，立即放回、不记入 gapUI。调用方持有 t.mu。
func (s *Service) suspendLiveLocked(t *thread) {
	ids := t.live.PendingUIIDs()
	if t.live.PlanProposal != nil {
		ids = append(ids, PlanRequestID)
	}
	t.live.Reset()
	if s.syncSubagentsLocked(t) {
		s.publish(s.ctx, t.id)
	}
	s.reapplyHostUILocked(t)
	for _, id := range ids {
		if _, ok := t.hostUI[id]; ok {
			continue
		}
		if t.gapUI == nil {
			t.gapUI = make(map[string]bool, len(ids))
		}
		t.gapUI[id] = true
	}
}

// reapplyHostUILocked 把 hostUI 按 id 顺序放回实时缓冲（Reset 之后）。调用方持有 t.mu。
func (s *Service) reapplyHostUILocked(t *thread) {
	for _, id := range slices.Sorted(maps.Keys(t.hostUI)) {
		t.live.ApplyFrame(t.hostUI[id])
	}
}

// broadcastLiveResetLocked 向客户端广播 live.reset，随后重发 hostUI 的请求帧：客户端在 live.reset 时清空待答请求，
// 而 hostUI 在服务端已放回。调用方持有 t.mu。
func (s *Service) broadcastLiveResetLocked(t *thread, processEnded bool) {
	s.out().LiveReset(t.id, processEnded)
	for _, id := range slices.Sorted(maps.Keys(t.hostUI)) {
		s.out().Frame(t.id, t.hostUI[id])
	}
}

// reconcileGapUILocked 在 gap 之后的重新同步完成时，对没有重现的待答请求发 InputResolved（它们在断连期间已作答或取消）。
// 调用方持有 t.mu。
func (s *Service) reconcileGapUILocked(t *thread) {
	if len(t.gapUI) == 0 {
		return
	}
	o := s.observer()
	for id := range t.gapUI {
		still := t.live.HasUI(id)
		if id == PlanRequestID {
			still = t.live.PlanProposal != nil
		}
		if !still {
			o.InputResolved(t.id, id)
		}
	}
	t.gapUI = nil
}

// errorReason 返回 error 状态的原因：所在 orb 为 failed 时取导致失败的原因；否则线程 failed（agent 没能启动）时
// 取 agent 失败原因（同 Thread.error 的 agent_failed）；回合被 agent 崩溃打断（agent_crashed）时为退出码说明；其余为空。
// 调用方持有 t.mu。
func (s *Service) errorReason(ctx context.Context, t *thread) string {
	if s.orbErrored(t.orbID) {
		reason, err := orbs.FailureReason(ctx, s.st.Q, t.orbID)
		if err != nil {
			slog.Warn("threads: 读取 orb 失败原因失败", "orb", t.orbID, "err", err)
		}
		return reason
	}
	if t.failed {
		reason, _ := s.agentFailReason(t.id)
		return reason
	}
	if e := s.agentCrashError(t.id); e != nil && e.Detail != nil {
		return "agent crashed mid-turn (exit code " + *e.Detail + ")"
	}
	return ""
}

// publicShares 返回线程未撤销的公开分享数（0 时 nil，字段省略）。
func (s *Service) publicShares(ctx context.Context, threadID string) *int {
	n, err := s.st.Reader().CountActiveThreadShares(ctx, threadID)
	if err != nil || n == 0 {
		return nil
	}
	v := int(n)
	return &v
}
