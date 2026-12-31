package coord

import (
	"context"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/proactive"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/transcript"
	"github.com/Lynricsy/Oryn/internal/uiprompt"
)

// M41：主线默认沉默，说话是工具调用。只有 tell_owner 的内容（和主人回合以纯文本结束时的送达兜底）进主人的视线：写进
// main_messages、置未读、没人在看时推送；其余 assistant 文本、思考与工具调用都是幕后。普通助手对话不受影响。

// ToolTellOwner 是主线专属的发言工具。
const ToolTellOwner = transcript.ToolTellOwner

// tellOwnerMax 是一条消息的字符上限；mainPushMax 是推送正文的字符上限。
const (
	tellOwnerMax = 8000
	mainPushMax  = 200
)

// 主线消息的来源（main_messages.source）。
const (
	mainMsgTool     = "tool"
	mainMsgFallback = "fallback"
)

// quietAfterTell 是说过话之后调用也不算「干了活没汇报」的工具：派出的线程、定时与提问卡的回答到时会叫醒主线，事项、备忘与建议是记账。
var quietAfterTell = map[string]bool{
	ToolCreateThread: true, ToolSendMessage: true, ToolSetSchedule: true, ToolItemAdd: true, ToolItemUpdate: true,
	ToolUpdateNotes: true, ToolSuggestAction: true, ToolLoadTools: true,
	ToolAskOwner: true, ToolWithdrawQuestion: true,
}

// closeOutText 是收尾提醒（D2）：主人回合里说过话，之后又干了活却没再汇报。
const closeOutText = "[Oryn self-check · automatic] You did more work after your last message but did not tell the owner the result. " +
	"If the owner should know how it went, tell them now with tell_owner. If there is nothing worth adding, do nothing."

// watchCheckText 是兜底代发的消息在说「我在盯」时的追问（M55）：那条消息没经过 tell_owner 的盯守核验。
const watchCheckText = "[Oryn self-check · automatic] Your last reply told the owner you are watching something, but it was not sent with tell_owner and no watch was verified. " +
	"If you are watching, make sure a schedule on this conversation does it and is linked to its item, then confirm to the owner with tell_owner and watch.scheduleId. If you are not, tell the owner plainly that you are not watching it."

func tellOwnerDef() apigen.OmpFrame {
	watch := obj{"type": "object", "additionalProperties": false, "required": []string{"scheduleId"}, "properties": obj{
		"scheduleId": str("The enabled schedule (sch_…) on this conversation that does the watching."),
	}, "description": "Required when the message says you are watching something or will tell the owner when it changes: the schedule that will wake you, linked to the item it belongs to."}
	basis := obj{"type": "array", "maxItems": basisMax, "items": obj{"type": "object", "additionalProperties": false, "required": []string{"kind", "ref"}, "properties": obj{
		"kind":  enum("What the reference is.", "thread", "item", "schedule", "finding", "url"),
		"ref":   str("Thread id, item number, schedule id (sch_…), research run id (rsr_…) or https URL."),
		"title": str("For a url: the page's title. The owner sees it in the source list."),
	}}, "description": "What this message rests on: the web pages its facts come from, and the threads, items or schedules it is about. The owner opens them from the message's menu (Message source), so do not list them in text. At most 12 in total: when there are more (several findings in one message), keep the ones that support what you say."}
	return essentialTool(ToolTellOwner, "Send one message to the owner: each call is one message bubble, and several calls arrive in the order you make them. Apart from views, this is the only way the owner sees anything from you here: your other text, thinking and tool calls stay behind the scenes. If nothing is worth the owner's attention, do not call it.", obj{
		"text":    str("The message, in Markdown (at most 8000 characters)."),
		"endTurn": boolean("End your turn right after this message (default false)."),
		"urgent":  boolean("Only for something the owner did not ask for: true when waiting would cost the owner or make the message useless (a deadline today, stock about to run out). Ignored for answers and for results the owner asked for."),
		"watch":   watch,
		"basis":   basis,
	}, "text")
}

// SerialHostTool 实现 threads.Coordinator：tell_owner 与 say_in_room 在本对话内按模型写的顺序一条一条落库（M46：每回合
// 帖数上限的计数与写入也因此不会并发穿过）；update_room_board 同理（每回合改写次数的计数与写入）。主线上的视图也是一次
// 投递，与 tell_owner 同序；别的助手对话里视图不排队（await 的视图要能同时挂起）。
func (s *Service) SerialHostTool(name string, main bool) bool {
	return name == ToolTellOwner || name == ToolSayInRoom || name == ToolUpdateRoomBoard || (main && transcript.IsViewTool(name))
}

// SetMainPush 设置主线消息的推送（server 接到 notify）：tell_owner 与送达兜底写入后，没有客户端在看主线时调用（D3）。
func (s *Service) SetMainPush(fn func(ctx context.Context, threadID, text string)) { s.mainPush = fn }

// toolTellOwner 是主线的 tell_owner：幂等写 main_messages（同一工具调用只记一条），置未读、推送。
func (s *Service) toolTellOwner(ctx context.Context, c toolCtx) threads.HostToolResult {
	if c.Kind != threads.KindAssistant || !s.isMain(ctx, c.ThreadID) {
		return failResult(errf("unknown_tool", "no tool named %q", c.Name))
	}
	var a struct {
		Text    string `json:"text"`
		EndTurn bool   `json:"endTurn"`
		Urgent  bool   `json:"urgent"`
		Watch   *struct {
			ScheduleID string `json:"scheduleId"`
		} `json:"watch"`
		Basis []basisRef `json:"basis"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return failResult(err)
	}
	text := strings.TrimSpace(a.Text)
	switch {
	case text == "":
		return failResult(errf(CodeInvalid, "text is required"))
	case utf8.RuneCountInString(text) > tellOwnerMax:
		return failResult(errf(CodeInvalid, "the message has %d characters; the limit is %d — split it or shorten it", utf8.RuneCountInString(text), tellOwnerMax))
	}
	// 同一工具调用重放：照首次落库的结果回答，不再按此刻（可能已变）的盯守与回合状态重新核验、判定
	if c.ToolCallID != "" {
		if m, err := s.st.Q.GetMainMessageByToolCall(ctx, db.GetMainMessageByToolCallParams{ThreadID: c.ThreadID, ToolCallID: &c.ToolCallID}); err == nil {
			details := map[string]any{"ok": true, "messageId": m.ID, "delivery": storedDelivery(m)}
			if a.EndTurn {
				details["orynEndTurn"] = true
			}
			return threads.HostToolResult{Text: jsonText(details), Details: details}
		}
	}
	// M55：核验依据与盯守；任一不过都不落库
	basis, err := cleanBasis(a.Basis)
	if err != nil {
		return failResult(err)
	}
	var watch *watchInfo
	switch {
	case a.Watch != nil:
		w, err := s.checkWatch(ctx, c, strings.TrimSpace(a.Watch.ScheduleID))
		if err != nil {
			return failResult(err)
		}
		watch = &w
	case claimsWatch(text):
		return failResult(errf(CodeWatchRequired, "this message says you are watching something or will report a change, but no watch was given. "+
			"Set a schedule on this conversation with set_schedule (pass item to link it), then send the message again with watch.scheduleId. "+
			"If you are not promising to watch, rephrase."))
	}
	class, trig := s.classifySpeech(ctx, c)
	sp := speech{class: class, urgent: a.Urgent && class == classProactive}
	id, pr, err := s.recordMainMessage(ctx, c.ThreadID, db.InsertMainMessageParams{Text: text, Source: mainMsgTool, ToolCallID: &c.ToolCallID}, sp)
	if err != nil {
		return failResult(err)
	}
	details := map[string]any{"ok": true, "messageId": id, "delivery": deliveryDetails(sp, pr, trig)}
	if watch != nil {
		details["watch"] = watch
	}
	if len(basis) > 0 {
		details["basis"] = basis
	}
	// M49：消息在向主人提问而读起来费劲（选项写在正文里、问题太长、带哈希）时附一条 Tip；消息已照原样发出
	if adv := uiprompt.MessageAdvice(text); adv != nil {
		details["tip"] = adv.Tip
	}
	if a.EndTurn {
		details["orynEndTurn"] = true
	}
	return threads.HostToolResult{Text: jsonText(details), Details: details}
}

// deliveryDetails 是工具结果里的 delivery：档位、是否推送、没推送的原因与触发来源（M55）。
func deliveryDetails(sp speech, pr pushResult, trig *speechTrigger) map[string]any {
	d := map[string]any{"class": sp.class, "pushed": pr.Pushed}
	if sp.urgent {
		d["urgent"] = true
	}
	if pr.Reason != "" {
		d["reason"] = pr.Reason
	}
	if trig != nil {
		d["trigger"] = trig
	}
	return d
}

// storedDelivery 由落库的一行还原 tell_owner 结果里的 delivery（重放用；触发来源不落库，不还原）。
func storedDelivery(m db.MainMessage) map[string]any {
	d := map[string]any{"class": m.Class, "pushed": m.PushedAt != nil}
	if m.Bucket != nil && *m.Bucket == bucketUrgent {
		d["urgent"] = true
	}
	switch {
	case m.PushedAt != nil:
	case m.SeenAt != nil && *m.SeenAt == m.CreatedAt:
		d["reason"] = pushFocused
	case m.Class == classProactive:
		d["reason"] = pushQuota
	}
	return d
}

// speech 是一条主线消息的档位（M55）。
type speech struct {
	class  string // 空 = agreed
	urgent bool
}

// pushResult 是一条主线消息的推送结果（M55）。
type pushResult struct {
	Pushed bool
	// Reason 是没推送的原因：pushFocused（主人正在看）/ pushQuota（主动配额用完）；推送了或没有推送通道时为空。
	Reason string
}

// recordMainMessage 写一条主线消息（bot_id = 主线所属的 Bot）；新写入时置未读，主人正在看时记为已看，否则经投递关口
// 按 D3 推送（主动消息受每 24 小时的配额约束，M55）。重复（同一工具调用 / 同一回合的兜底）时返回已有的 id、不再通知。
func (s *Service) recordMainMessage(ctx context.Context, threadID string, p db.InsertMainMessageParams, sp speech) (string, pushResult, error) {
	b, err := s.threadBot(ctx, threadID)
	if err != nil {
		return "", pushResult{}, err
	}
	if sp.class == "" {
		sp.class = classAgreed
	}
	now := s.nowMs()
	p.ID, p.ThreadID, p.BotID, p.CreatedAt, p.Class = ids.New("mmsg"), threadID, b.ID, now, sp.class
	n, err := s.st.Q.InsertMainMessage(ctx, p)
	if err != nil {
		return "", pushResult{}, err
	}
	if n == 0 {
		if p.Source == mainMsgTool {
			if m, err := s.st.Q.GetMainMessageByToolCall(ctx, db.GetMainMessageByToolCallParams{ThreadID: threadID, ToolCallID: p.ToolCallID}); err == nil {
				return m.ID, pushResult{Pushed: m.PushedAt != nil}, nil
			}
		}
		return "", pushResult{}, nil
	}
	s.th.MarkSpoke(ctx, threadID)
	if s.cfg.Watching != nil && s.cfg.Watching(threadID) {
		if err := s.st.Q.SetMainMessageSeen(ctx, db.SetMainMessageSeenParams{SeenAt: &now, ID: p.ID}); err != nil {
			slog.Warn("coord: 标记主线消息已看失败", "message", p.ID, "err", err)
		}
		return p.ID, pushResult{Reason: pushFocused}, nil
	}
	if s.mainPush == nil {
		return p.ID, pushResult{}, nil
	}
	if ok, reason := s.claimPush(ctx, p.ID, sp, now); !ok {
		return p.ID, pushResult{Reason: reason}, nil
	}
	// 与完成通知的正文同一上限（notify.lastAssistantText）
	s.mainPush(context.WithoutCancel(ctx), threadID, truncRunes(p.Text, mainPushMax))
	return p.ID, pushResult{Pushed: true}, nil
}

// claimPush 把一条新写入的主线消息记为已推送；主动消息先占一份配额（紧急的先用紧急份额，用完再用普通份额），都用完时
// 返回 (false, pushQuota)、不推送。配额跨所有 Bot 合计，按过去 24 小时实际推送的次数算；计数与记账在 quotaMu 下串行。
// 主动消息记账失败时不推送（不能占不到配额就推）；约定的消息记账失败只记日志，照常推送。
func (s *Service) claimPush(ctx context.Context, id string, sp speech, now int64) (bool, string) {
	if sp.class != classProactive {
		if err := s.st.Q.MarkMainMessagePushed(ctx, db.MarkMainMessagePushedParams{PushedAt: &now, ID: id}); err != nil {
			slog.Warn("coord: 记录主线推送失败", "message", id, "err", err)
		}
		return true, ""
	}
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	set, err := proactive.Load(ctx, s.st.Q)
	if err != nil {
		slog.Warn("coord: 读取主动设置失败，按缺省配额", "err", err)
	}
	used, err := s.st.Q.CountMainPushesSince(ctx, new(now-proactive.Window.Milliseconds()))
	if err != nil {
		slog.Warn("coord: 统计主动推送失败，本条不推送", "err", err)
		return false, ""
	}
	var bucket string
	switch {
	case sp.urgent && used.Urgent < set.UrgentDaily:
		bucket = bucketUrgent
	case used.Normal < set.NormalDaily:
		bucket = bucketNormal
	default:
		return false, pushQuota
	}
	if err := s.st.Q.MarkMainMessagePushed(ctx, db.MarkMainMessagePushedParams{PushedAt: &now, Bucket: &bucket, ID: id}); err != nil {
		slog.Warn("coord: 记录主动推送失败，本条不推送", "message", id, "err", err)
		return false, ""
	}
	return true, ""
}

// mainChain 是主线最后一个回合链：由一条 user 消息开启，到分支末尾。
type mainChain struct {
	// key 是开启它的 user 条目 id；由系统通知（追问、恢复、看门狗）开启时为空（不核查）。
	key string
	// since 是开启消息的时间；owner 为真表示开启消息是主人亲自发的（不是 "[Oryn " 开头的自动消息），或是主人在提问卡上的回答。
	since int64
	owner bool
	// reply 是链里说完的全部答复（agent 可能分几段说完）；last / replyEntry 是最后一条有文本的 assistant 消息与其条目 id。
	reply, last, replyEntry string
	// tells 是链里投递（tell_owner 与视图）调用的工具调用 id（按出现顺序）；workAfterTell 为真表示最后一次投递之后还调用过
	// 别的工具。
	tells         []string
	workAfterTell bool
}

// lastMainChain 从活动分支取最后一个回合链。
func lastMainChain(branch []transcript.Entry) mainChain {
	start := -1
	var c mainChain
	for i := len(branch) - 1; i >= 0; i-- {
		m, ok := transcript.ParseMessage(branch[i])
		if !ok || m.Role != "user" {
			continue
		}
		for _, h := range systemNoticeHeads {
			if strings.HasPrefix(m.Text, h) {
				return mainChain{}
			}
		}
		start, c.key = i, branch[i].EntryID
		if branch[i].TS != nil {
			c.since = *branch[i].TS
		}
		text := strings.TrimSpace(m.Text)
		c.owner = !transcript.IsAutomatedUserText(text) || isQuestionAnswer(text)
		break
	}
	if start < 0 {
		return mainChain{}
	}
	var said transcript.AnswerTracker
	for _, e := range branch[start+1:] {
		said.AddEntry(e)
		m, ok := transcript.ParseMessage(e)
		if !ok || m.Role != "assistant" {
			continue
		}
		if strings.TrimSpace(m.Text) != "" {
			c.last, c.replyEntry = m.Text, e.EntryID
		}
		for _, tc := range m.ToolCalls {
			if transcript.IsSpeechTool(tc.Name) {
				c.tells, c.workAfterTell = append(c.tells, tc.ID), false
			} else if tc.Name == ToolAskOwner {
				c.workAfterTell = false // 做完的事已经写进提问里
			} else if len(c.tells) > 0 && !quietAfterTell[tc.Name] {
				c.workAfterTell = true
			}
		}
	}
	c.reply = strings.Join(transcript.AnswerTexts(said.Answers()), "\n\n")
	return c
}

// checkMainTurn 在主线一回合结束（回到 idle 或只剩控制面确认卡的 awaiting_input、转录入库）后核查：主人亲发的回合以纯文本
// 结束、没调 tell_owner → 以最后的文本送达一次（兜底）；自动回合以纯文本结束 → 沉默（D1）。然后至多追问一次：主人回合里
// 说过话又干了活没汇报（D2），或说出口的最后一条消息承诺了稍后汇报却没有东西会叫醒它（M40 承诺核查）。同一开启消息至多
// 兜底一次、追问一次。M49：主人回合不追问时，Bot 在首轮就结束首轮（endFirstRun）。
func (s *Service) checkMainTurn(ctx context.Context, mainID string) {
	t, err := s.st.Q.GetThread(ctx, mainID)
	if err != nil || t.ArchivedAt != nil || !s.mainSettled(t) {
		return // 又开始了新回合（它结束时再核查），或主线不在
	}
	branch, err := s.activeBranch(ctx, t)
	if err != nil {
		slog.Warn("coord: 主线回合核查读取转录失败", "thread", mainID, "err", err)
		return
	}
	c := lastMainChain(branch)
	if c.key == "" {
		return
	}
	b, err := s.threadBot(ctx, mainID)
	if err != nil || c.since < b.SpeechSince {
		return // 切换之前开始的回合按旧规则，已经说出口了
	}
	// 本链说出口的消息按工具调用 id 关联（不按时间：orb 与控制面的时钟可能有偏差）；调用失败的没有记录
	var msgs []db.MainMessage
	for _, id := range c.tells {
		m, err := s.st.Q.GetMainMessageByToolCall(ctx, db.GetMainMessageByToolCallParams{ThreadID: mainID, ToolCallID: &id})
		if err == nil {
			msgs = append(msgs, m)
		}
	}
	told := len(msgs) > 0
	// fallbackWatch：兜底代发的这条是新写入的，且在说「我在盯」（绕过了 tell_owner 的核验，M55）
	fallbackWatch := false
	if !told && c.owner && strings.TrimSpace(c.reply) != "" {
		anchor := c.replyEntry
		id, _, err := s.recordMainMessage(ctx, mainID, db.InsertMainMessageParams{
			Text: strings.TrimSpace(c.reply), Source: mainMsgFallback, AnchorEntryID: &anchor, TurnKey: &c.key,
		}, speech{})
		if err != nil {
			slog.Warn("coord: 主线送达兜底失败", "thread", mainID, "err", err)
		}
		fallbackWatch = id != "" && claimsWatch(c.last)
		msgs = append(msgs, db.MainMessage{Text: c.last})
	}
	var check string
	switch {
	case fallbackWatch:
		check = watchCheckText
	case c.owner && told && c.workAfterTell:
		check = closeOutText
	case len(msgs) > 0 && promisesLater(msgs[len(msgs)-1].Text) && !s.willWake(ctx, mainID, c.since):
		check = selfCheckText
	default:
		// 本回合不再追问才算主人回合真正结束：首轮在这里结束（M49；有追问时顺延到下一个主人回合）
		if c.owner && b.FirstRun == 1 {
			s.endFirstRun(ctx, t, b.ID)
		}
		return
	}
	s.mu.Lock()
	bm := s.mainOfLocked(mainID)
	if bm == nil || bm.promiseKey == c.key {
		s.mu.Unlock()
		return
	}
	bm.promiseKey = c.key
	s.mu.Unlock()
	s.markMainAutoTurn(mainID)
	if _, err := s.autoDeliverFn(ctx, mainID, threads.AutoMessage{Text: check, Tag: ids.New("chk")}, nil); err != nil {
		slog.Warn("coord: 投递主线追问失败", "thread", mainID, "err", err)
		s.clearMainAutoTurn(mainID)
	}
}

// mainSettled 报告主线是否没有回合在跑：idle，或 awaiting_input 只因控制面确认卡（M42：卡不阻塞 agent，回合已结束）。
// 库里的 awaiting_input 分不出是卡还是 agent 自己在等作答，所以问线程服务（本进程没碰过它时按回合未结束处理）。
func (s *Service) mainSettled(t db.Thread) bool {
	switch t.State {
	case threads.StateIdle:
		return true
	case threads.StateAwaitingInput:
		p, ok := s.progressFn(t.ID)
		return ok && p.CardsOnly
	}
	return false
}
