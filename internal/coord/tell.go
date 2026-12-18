package coord

import (
	"context"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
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

// quietAfterTell 是说过话之后调用也不算「干了活没汇报」的工具：派出的线程与定时到时会叫醒主线，事项、备忘与建议是记账。
var quietAfterTell = map[string]bool{
	ToolCreateThread: true, ToolSendMessage: true, ToolSetSchedule: true, ToolItemAdd: true, ToolItemUpdate: true,
	ToolUpdateNotes: true, ToolSuggestAction: true, ToolLoadTools: true,
}

// closeOutText 是收尾提醒（D2）：主人回合里说过话，之后又干了活却没再汇报。
const closeOutText = "[Oryn self-check · automatic] You did more work after your last message but did not tell the owner the result. " +
	"If the owner should know how it went, tell them now with tell_owner. If there is nothing worth adding, do nothing."

func tellOwnerDef() apigen.OmpFrame {
	return essentialTool(ToolTellOwner, "Send one message to the owner: each call is one message bubble, and several calls arrive in the order you make them. Apart from views, this is the only way the owner sees anything from you here: your other text, thinking and tool calls stay behind the scenes. If nothing is worth the owner's attention, do not call it.", obj{
		"text":    str("The message, in Markdown (at most 8000 characters)."),
		"endTurn": boolean("End your turn right after this message (default false)."),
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
	id, err := s.recordMainMessage(ctx, c.ThreadID, db.InsertMainMessageParams{Text: text, Source: mainMsgTool, ToolCallID: &c.ToolCallID})
	if err != nil {
		return failResult(err)
	}
	details := map[string]any{"ok": true, "messageId": id}
	// M49：消息在向主人提问而读起来费劲（选项写在正文里、问题太长、带哈希）时附一条 Tip；消息已照原样发出
	if adv := uiprompt.MessageAdvice(text); adv != nil {
		details["tip"] = adv.Tip
	}
	if a.EndTurn {
		details["orynEndTurn"] = true
	}
	return threads.HostToolResult{Text: jsonText(details), Details: details}
}

// recordMainMessage 写一条主线消息（bot_id = 主线所属的 Bot）；新写入时置未读并按 D3 推送，重复（同一工具调用 / 同一
// 回合的兜底）时返回已有的 id、不再通知。
func (s *Service) recordMainMessage(ctx context.Context, threadID string, p db.InsertMainMessageParams) (string, error) {
	b, err := s.threadBot(ctx, threadID)
	if err != nil {
		return "", err
	}
	p.ID, p.ThreadID, p.BotID, p.CreatedAt = ids.New("mmsg"), threadID, b.ID, s.nowMs()
	n, err := s.st.Q.InsertMainMessage(ctx, p)
	if err != nil {
		return "", err
	}
	if n == 0 {
		if p.Source == mainMsgTool {
			if m, err := s.st.Q.GetMainMessageByToolCall(ctx, db.GetMainMessageByToolCallParams{ThreadID: threadID, ToolCallID: p.ToolCallID}); err == nil {
				return m.ID, nil
			}
		}
		return "", nil
	}
	s.th.MarkSpoke(ctx, threadID)
	if s.mainPush != nil && !s.th.Focused(threadID) {
		// 与完成通知的正文同一上限（notify.lastAssistantText）
		s.mainPush(context.WithoutCancel(ctx), threadID, truncRunes(p.Text, mainPushMax))
	}
	return p.ID, nil
}

// mainChain 是主线最后一个回合链：由一条 user 消息开启，到分支末尾。
type mainChain struct {
	// key 是开启它的 user 条目 id；由系统通知（追问、恢复、看门狗）开启时为空（不核查）。
	key string
	// since 是开启消息的时间；owner 为真表示开启消息是主人亲自发的（不是 "[Oryn " 开头的自动消息）。
	since int64
	owner bool
	// reply / replyEntry 是链里最后一条有文本的 assistant 消息与其条目 id。
	reply, replyEntry string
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
		c.owner = !transcript.IsAutomatedUserText(strings.TrimSpace(m.Text))
		break
	}
	if start < 0 {
		return mainChain{}
	}
	for _, e := range branch[start+1:] {
		m, ok := transcript.ParseMessage(e)
		if !ok || m.Role != "assistant" {
			continue
		}
		if strings.TrimSpace(m.Text) != "" {
			c.reply, c.replyEntry = m.Text, e.EntryID
		}
		for _, tc := range m.ToolCalls {
			if transcript.IsSpeechTool(tc.Name) {
				c.tells, c.workAfterTell = append(c.tells, tc.ID), false
			} else if len(c.tells) > 0 && !quietAfterTell[tc.Name] {
				c.workAfterTell = true
			}
		}
	}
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
	if !told && c.owner && strings.TrimSpace(c.reply) != "" {
		anchor := c.replyEntry
		if _, err := s.recordMainMessage(ctx, mainID, db.InsertMainMessageParams{
			Text: strings.TrimSpace(c.reply), Source: mainMsgFallback, AnchorEntryID: &anchor, TurnKey: &c.key,
		}); err != nil {
			slog.Warn("coord: 主线送达兜底失败", "thread", mainID, "err", err)
		}
		msgs = append(msgs, db.MainMessage{Text: c.reply})
	}
	var check string
	switch {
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
