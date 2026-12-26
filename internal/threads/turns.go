package threads

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 带标签投递的终态（契约 C1）。
const (
	TurnCompleted = "completed"
	TurnAborted   = "aborted"
	TurnError     = "error"
	TurnUnknown   = "unknown"
)

// TurnEvent 是一次带标签的自动化投递（AutoMessage.Tag / CreateParams.Tag）的终态。
// 标签约定：定时用运行 id（srn_…），协调回报用登记代号（rep_…）；标签为空 = 不跟踪。
type TurnEvent struct {
	ThreadID, Tag string
	Status        string // TurnCompleted / TurnAborted / TurnError / TurnUnknown
	Local         bool   // omp 本地处理，没有开启回合（Status = completed）
	Error         string // Status == error 时的原因
	// Text 是所属回合最后一条有文本的 assistant 消息（至多 MaxTurnTextRunes 字符；需要更短的消费方自行截断）；
	// HasText 为假表示控制面没有看到该回合的 agent_end（消费方退回读库）。
	Text    string
	HasText bool
	// Quiet 为真表示该回合安静结束：工作线程里全由自动化投递的这段活动，agent 的最后一条回复是 [SILENT]（silentReply）。
	// 线程已按沉默处理（不置未读、不发完成通知）；消费方据此不再交给助手。
	Quiet bool
	// NotRun 为真表示这次投递确定没有执行：没写给 agent、被拒收，或排队时被移走（Status 为 TurnError）。主人停止作废的只在 RecoveredOutcomeMatch 里为真。
	NotRun bool
	// Stop 是中止这个回合的一方（Status 为 TurnAborted 时）；零值 = 来源不明。
	Stop Stopper
}

// ModelFailed 报告回合是否执行过并以模型出错收尾。没执行、agent 崩溃或退出、结局不明都不算（只有看到过这个进程的 agent_end
// 才有 HasText）。
func (e TurnEvent) ModelFailed() bool {
	return e.Status == TurnError && e.HasText && !e.NotRun && e.Error != crashErrorReason
}

// orynTagKey 是首条提示词在持久化帧上携带投递标签的 Oryn 扩展字段（与 orynAttachments 同样的做法）：
// 控制面在下发前删除它；客户端帧上的同名字段一律删除并丢弃（客户端不能伪造标签）。
const orynTagKey = "orynTag"

// maxTurnRefs 是等 prompt_result 的回合登记上限；溢出时丢最早一项（有标签则发 unknown）。
const maxTurnRefs = 64

// MaxTurnTextRunes 是 TurnEvent.Text 的上限：要容下研究员按规格最长的报告（web：2000 字摘要加 10 条来源；mcp：5 条
// 2000 字的发现，均以末尾的 json 块结尾）连同它前面的正文，研究结算靠完整的末尾 json 块解析。
const MaxTurnTextRunes = 32000

// defaultProviderError 是 assistant 消息 stopReason == error 却没有 errorMessage 时的原因。
const defaultProviderError = "provider request failed"

// turnRef 是一次已获成功应答、等 prompt_result 的 prompt / abort_and_prompt（含无标签的，按应答顺序）。
type turnRef struct {
	cmdID, tag string
}

// yieldInfo 是最近一次 yield 的 agent_end 推出的回合结局。
type yieldInfo struct {
	status, err, text string
	quiet             bool
}

// newCmdIDPrefix 是一个 Service 的命令 id 随机段（规则 9）：重启后 orbd 重放的旧应答 / 旧 prompt_result 不会撞上新命令的 id。
func newCmdIDPrefix() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return "oryn-" + hex.EncodeToString(b[:]) + "-"
}

// takeTag 取出并删除帧上的 orynTag，返回标签与去掉该字段后的帧；没有该字段时原样返回。
func takeTag(frame json.RawMessage) (string, json.RawMessage) {
	var m map[string]json.RawMessage
	if json.Unmarshal(frame, &m) != nil {
		return "", frame
	}
	raw, has := m[orynTagKey]
	if !has {
		return "", frame
	}
	delete(m, orynTagKey)
	var tag string
	_ = json.Unmarshal(raw, &tag)
	out, err := json.Marshal(m)
	if err != nil {
		return "", frame
	}
	return tag, out
}

// endTurn 发一次 TurnEvent。调用方通常持有 t.mu（Observer 只入队）。
func (s *Service) endTurn(threadID string, ev TurnEvent) {
	ev.ThreadID = threadID
	s.observer().TurnEnded(ev)
}

// failTagged 以 error 结算一条带标签、尚未得到终态的命令（失败应答，含合成的）及其附带标签，并清掉标签保证只结算一次。
func (s *Service) failTagged(threadID string, p *pendingCmd, msg string) {
	s.endTagged(threadID, p, TurnEvent{Status: TurnError, Error: msg})
}

// failTaggedAs 同 failTagged；notRun 见 TurnEvent.NotRun（附带标签是续跑接着的回合，那几次投递执行过）。
func (s *Service) failTaggedAs(threadID string, p *pendingCmd, msg string, notRun bool) {
	if p != nil {
		s.endTagged(threadID, p, TurnEvent{Status: TurnError, Error: msg, NotRun: notRun && len(p.extraTags) == 0})
	}
}

// endTagged 同 failTagged，终态由 ev 给出：写给 agent 之后就没有了消息的是 TurnUnknown。
func (s *Service) endTagged(threadID string, p *pendingCmd, ev TurnEvent) {
	if p == nil {
		return
	}
	if p.tag != "" {
		tag := p.tag
		p.tag = ""
		ev.Tag = tag
		s.endTurn(threadID, ev)
	}
	for _, tag := range p.extraTags {
		ev.Tag = tag
		s.endTurn(threadID, ev)
	}
	p.extraTags = nil
}

// settleResponseLocked 在应答交给发起方之后结算带标签的投递（规则 3）。调用方持有 t.mu。
func (s *Service) settleResponseLocked(t *thread, p *pendingCmd, env omprpc.Envelope, r responseHead) {
	switch p.cmdType {
	case "prompt", "abort_and_prompt":
		if !r.Success {
			s.failTaggedInput(t.id, p.inputKey(), p.taggedSha, env.ErrorText())
			s.failTaggedAs(t.id, p, env.ErrorText(), true)
			return
		}
		var d struct {
			AgentInvoked *bool `json:"agentInvoked"`
		}
		_ = json.Unmarshal(r.Data, &d)
		if d.AgentInvoked != nil && !*d.AgentInvoked {
			for _, tag := range append([]string{p.tag}, p.extraTags...) {
				if tag != "" {
					s.endTurn(t.id, TurnEvent{Tag: tag, Status: TurnCompleted, Local: true})
				}
			}
			p.tag, p.extraTags = "", nil
			return
		}
		s.addTurnLocked(t, turnRef{cmdID: env.ID, tag: p.tag})
		t.steers = append(t.steers, p.extraTags...)
		p.tag, p.extraTags = "", nil
	case "steer":
		if !r.Success {
			s.failTaggedInput(t.id, p.inputKey(), p.taggedSha, env.ErrorText())
		}
		if p.tag == "" {
			return
		}
		if !r.Success {
			s.failTaggedAs(t.id, p, env.ErrorText(), true)
			return
		}
		t.steers = append(t.steers, p.tag)
		p.tag = ""
	}
}

// addTurnLocked 登记一个等 prompt_result 的回合；超过上限时丢最早一项。调用方持有 t.mu。
func (s *Service) addTurnLocked(t *thread, ref turnRef) {
	if len(t.turns) >= maxTurnRefs {
		old := t.turns[0]
		t.turns = t.turns[1:]
		if old.tag != "" {
			s.endTurn(t.id, TurnEvent{Tag: old.tag, Status: TurnUnknown})
		}
	}
	t.turns = append(t.turns, ref)
}

// trackLostLocked 在 agent 流丢帧（onFramesLost）时把已下发、应答可能丢失的带标签消息命令转为等 prompt_result / agent_end：
// gap 只是帧不连续，命令本身已到达 agent，之后的 prompt_result（或重新同步）给出终态，不按失败结算。
// 调用方持有 t.mu，且在 failPendingLocked 之前调用。
func (s *Service) trackLostLocked(t *thread) {
	for id, p := range t.pending {
		if !p.sent || p.tag == "" {
			continue
		}
		switch p.cmdType {
		case "prompt", "abort_and_prompt":
			s.addTurnLocked(t, turnRef{cmdID: id, tag: p.tag})
			t.steers = append(t.steers, p.extraTags...)
			p.tag, p.extraTags = "", nil
		case "steer":
			t.steers = append(t.steers, p.tag)
			p.tag = ""
		}
	}
}

// endAllTurnsLocked 以同一终态结束全部仍在跟踪的带标签投递并清空登记（agent 退出、重新同步、线程删除）。
// 调用方持有 t.mu。
func (s *Service) endAllTurnsLocked(t *thread, status, errMsg string) {
	s.dropCrashResumeLocked(t) // 排定的续跑带着被打断回合的标签：线程删除等场合一并结算
	for _, ref := range t.turns {
		if ref.tag != "" {
			s.endTurn(t.id, TurnEvent{Tag: ref.tag, Status: status, Error: errMsg})
		}
	}
	for _, tag := range t.steers {
		s.endTurn(t.id, TurnEvent{Tag: tag, Status: status, Error: errMsg})
	}
	t.turns, t.steers = nil, nil
}

// agentEndFrame 是 agent_end 帧里结算所需的字段。
type agentEndFrame struct {
	IsTerminal *bool             `json:"isTerminal"`
	Yielded    *bool             `json:"yielded"`
	Messages   []json.RawMessage `json:"messages"`
}

// onAgentEndLocked 处理 agent_end（规则 4）：有跟踪中的投递，或这段活动全是自动化投递的工作线程时解析。
// 后者的回合以 [SILENT] 收尾时把这段活动标为沉默，随后的 recompute 不置未读、不发完成通知。
// 调用方持有 t.mu。
func (s *Service) onAgentEndLocked(t *thread, line []byte) {
	silenceable := t.kind == KindWork && t.autoOnly
	if len(t.turns)+len(t.steers) == 0 && !silenceable {
		return
	}
	var f agentEndFrame
	if json.Unmarshal(line, &f) != nil {
		return
	}
	terminal := f.IsTerminal == nil || *f.IsTerminal
	yielded := terminal
	if f.Yielded != nil {
		yielded = *f.Yielded
	}
	y := runOutcome(f.Messages)
	if silenceable && terminal && yielded && y.status == TurnCompleted && silentReply(y.text) {
		t.quiet, y.quiet = true, true
	}
	if yielded {
		t.lastYield = &y
	}
	if terminal && len(t.steers) > 0 {
		for _, tag := range t.steers {
			s.endTurn(t.id, TurnEvent{Tag: tag, Status: y.status, Error: y.err, Text: y.text, HasText: true, Quiet: y.quiet, Stop: t.stopOfLocked(y.status)})
		}
		t.steers = nil
	}
}

// silentMarker 是 agent 表示「没有值得告诉主人的」的回复标记（与 Hermes 定时的约定相同）。
const silentMarker = "[SILENT]"

// silentReply 报告回复是否表示安静结束：去掉首尾空白后整条是 [SILENT]，或第一个 / 最后一个非空行是 [SILENT]（不区分大小写）。
// 夹在句子中间的标记不算。
func silentReply(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	first, _, _ := strings.Cut(text, "\n")
	last := text[strings.LastIndexByte(text, '\n')+1:]
	return strings.EqualFold(strings.TrimSpace(first), silentMarker) || strings.EqualFold(strings.TrimSpace(last), silentMarker)
}

// promptResultFrame 是 prompt_result 帧里结算所需的字段。
type promptResultFrame struct {
	ID             string `json:"id"`
	Status         string `json:"status"`
	AgentInvoked   *bool  `json:"agentInvoked"`
	SessionSettled bool   `json:"sessionSettled"`
	Error          *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// onPromptResultLocked 处理 prompt_result（规则 5）：按 id 找回合（没有 id 时取最早一项），有标签则发终态。
// 调用方持有 t.mu。
func (s *Service) onPromptResultLocked(t *thread, line []byte, notStarted bool) {
	if len(t.turns) == 0 {
		return
	}
	var f promptResultFrame
	if json.Unmarshal(line, &f) != nil {
		return
	}
	idx := -1
	if f.ID == "" {
		idx = 0
	} else {
		for i, ref := range t.turns {
			if ref.cmdID == f.ID {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		return
	}
	ref := t.turns[idx]
	t.turns = append(t.turns[:idx], t.turns[idx+1:]...)
	if ref.tag == "" {
		return
	}
	ev := TurnEvent{Tag: ref.tag, Status: promptStatus(f.Status), Local: f.AgentInvoked != nil && !*f.AgentInvoked}
	ev.Stop = t.stopOfLocked(ev.Status)
	if f.Error != nil {
		ev.Error = f.Error.Message
	}
	if ev.Status == TurnError && ev.Error == "" {
		ev.Error = defaultProviderError
	}
	if notStarted {
		ev.HasText, ev.NotRun = true, true // 没有执行：没有正文，上一个回合的不是它的
	} else if y := t.lastYield; y != nil {
		ev.Text, ev.HasText, ev.Quiet = y.text, true, y.quiet
	}
	s.endTurn(t.id, ev)
}

// removeTagLocked 结算一条排队时被移走的投递。Core 之后仍会按别的回合的结局给它发 prompt_result，不能算它的。调用方持有 t.mu。
func (s *Service) removeTagLocked(t *thread, tag string) {
	if tag == "" {
		return
	}
	i := slices.IndexFunc(t.turns, func(ref turnRef) bool { return ref.tag == tag })
	j := slices.Index(t.steers, tag)
	switch {
	case i >= 0:
		t.turns[i].tag = ""
	case j >= 0:
		t.steers = slices.Delete(t.steers, j, j+1)
	default:
		return
	}
	s.endTurn(t.id, TurnEvent{Tag: tag, Status: TurnError, Error: queueRemovedError, HasText: true, NotRun: true})
}

// promptStatus 把 prompt_result.status 映射到 TurnEvent.Status（未知取值 → unknown）。
func promptStatus(st string) string {
	switch st {
	case TurnCompleted, TurnAborted, TurnError:
		return st
	}
	return TurnUnknown
}

// assistantHead 是 assistant 消息里判定结局的字段。
type assistantHead struct {
	Role         string `json:"role"`
	StopReason   string `json:"stopReason"`
	ErrorMessage string `json:"errorMessage"`
	StopDetails  struct {
		Type string `json:"type"`
	} `json:"stopDetails"`
}

// assistantOutcome 按 assistant 消息的 stopReason 给出结局：error → {error, errorMessage 或默认原因}，aborted → {aborted}，
// 其余 completed。
func assistantOutcome(h assistantHead) yieldInfo {
	switch h.StopReason {
	case "error":
		msg := h.ErrorMessage
		if msg == "" {
			msg = defaultProviderError
		}
		return yieldInfo{status: TurnError, err: msg}
	case "aborted":
		return yieldInfo{status: TurnAborted}
	}
	return yieldInfo{status: TurnCompleted}
}

// messageText 取一条 omp 消息（agent_end.messages 的元素）的文本，复用 transcript.ParseMessage。
func messageText(msg json.RawMessage) (role, text string) {
	payload, _ := json.Marshal(map[string]json.RawMessage{"message": msg})
	m, ok := transcript.ParseMessage(transcript.Entry{Type: "message", Payload: payload})
	if !ok {
		return "", ""
	}
	return m.Role, m.Text
}

// runOutcome 从回合的消息里推出结局：末尾向前第一条 assistant 决定状态，文本取最后一条有文本的 assistant 消息。
func runOutcome(messages []json.RawMessage) yieldInfo {
	y := yieldInfo{status: TurnCompleted}
	for i := len(messages) - 1; i >= 0; i-- {
		var h assistantHead
		if json.Unmarshal(messages[i], &h) == nil && h.Role == "assistant" {
			y = assistantOutcome(h)
			break
		}
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if role, text := messageText(messages[i]); role == "assistant" && strings.TrimSpace(text) != "" {
			y.text = truncText(text, MaxTurnTextRunes)
			break
		}
	}
	return y
}

// truncText 把 s 截到至多 n 个字符。
func truncText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// entryTime 是条目的时间（毫秒）：取条目的 timestamp，缺失时取 message.timestamp。
func entryTime(e transcript.Entry) int64 {
	if e.TS != nil {
		return *e.TS
	}
	var p struct {
		Message struct {
			Timestamp int64 `json:"timestamp"`
		} `json:"message"`
	}
	_ = json.Unmarshal(e.Payload, &p)
	return p.Message.Timestamp
}
