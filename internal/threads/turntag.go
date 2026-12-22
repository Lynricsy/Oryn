package threads

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
)

// M46：协调线程当前回合实际在执行的投递标签（HostToolCall.TurnTag / TurnOrigin.TurnTag）。
//
// omp 把排队的消息注入同一个 run：follow-up（streamingBehavior followUp 的 prompt、follow_up）在 run 本要停下时注入并继续
// 这个 run，不另发 agent_start；steer 在回合边界注入；排队 prompt 的 prompt_result 要等队列排空才成批发出，界定不了回合。
// 逐条可靠的信号只有注入时 agent 流上的 user 输入（message_start，role = user）：每条已发的消息命令被模型读到时作为一条
// user 消息出现。控制面在下发时记下消息命令（标签、正文），看到 user 输入时按正文认回它（先比全文，omp 改写过正文时比首行）：
//   - 认出的是 prompt / follow_up / abort_and_prompt，且同一批注入里只有这一条 user 输入 → 当前标签 = 它的投递标签（主人
//     消息为空）；
//   - 认不出、能认成几条标签不同的命令、同一批注入多条、steer（并入正在跑的回合）、崩溃续跑（一条命令带多个标签）→ 空；
//   - 下发 steer 或 abort 类命令、agent_start、yield 的 agent_end、帧缺口 → 空，直到下一条 user 输入认出新的回合；
//     session_settled 与 agent 退出另清空登记。
//
// 宁空勿错：空标签表示归属不明，房间按非房间回合处理（不镜像卡片帖、say_in_room 深度为 0）。

// maxTurnInputs 是等 user 输入认领的消息命令上限；溢出时丢最早一项。
const maxTurnInputs = 64

// maxInputHead 是首行比较的字节上限。
const maxInputHead = 512

// turnInput 是一条已下发、还没作为 user 输入出现的消息命令。
type turnInput struct {
	cmdID, tag string
	// sum 是正文的 SHA-256；head 是正文首行（至多 maxInputHead 字节）。
	sum  [32]byte
	head string
	// steer：steer 命令（并入正在跑的回合）；mixed：一条命令带多个投递标签（崩溃续跑）。
	steer, mixed bool
}

// inputHead 取正文首行（去掉行尾空白，至多 maxInputHead 字节）。
func inputHead(text string) string {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	text = strings.TrimRight(text, " \t\r")
	if len(text) > maxInputHead {
		text = text[:maxInputHead]
	}
	return text
}

// noteDispatchLocked 在命令写到 agent 流之后登记回合归属：消息命令记进 inputs；steer 与 abort 类命令让当前标签归属不明。
// 工作线程没有宿主工具调用、不需要当前标签，只登记带标签的投递（中途回复的归属，见 interim.go）。调用方持有 t.mu。
func noteDispatchLocked(t *thread, typ, id string, frame []byte, p *pendingCmd) {
	if t.kind == KindWork && (p == nil || p.tag == "") {
		return
	}
	if typ == "steer" || strings.HasPrefix(typ, "abort") {
		// steer 随时可能并入正在跑的回合；abort 类命令结束它
		t.turnTag = ""
	}
	if !messageCommands[typ] {
		return
	}
	var m struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(frame, &m)
	in := turnInput{cmdID: id, sum: sha256.Sum256([]byte(m.Message)), head: inputHead(m.Message), steer: typ == "steer"}
	if p != nil {
		in.tag, in.mixed = p.tag, len(p.extraTags) > 0
	}
	if len(t.inputs) >= maxTurnInputs {
		t.inputs = t.inputs[1:]
	}
	t.inputs = append(t.inputs, in)
}

// dropInputLocked 撤掉不会成为 user 输入的消息命令（失败应答、agentInvoked:false 的本地处理）。调用方持有 t.mu。
func dropInputLocked(t *thread, id string) {
	for i, in := range t.inputs {
		if in.cmdID == id {
			t.inputs = append(t.inputs[:i], t.inputs[i+1:]...)
			return
		}
	}
}

// takeInputLocked 按正文认领一条已下发的消息命令并移出登记：全文相同的取最早一条，没有时取首行相同的最早一条。
// 能认成的命令里标签、种类不全相同时 sure 为假。调用方持有 t.mu。
func takeInputLocked(t *thread, text string) (in turnInput, ok, sure bool) {
	sum, head := sha256.Sum256([]byte(text)), inputHead(text)
	match := func(c turnInput) bool { return c.sum == sum }
	pick := slices.IndexFunc(t.inputs, match)
	if pick < 0 {
		match = func(c turnInput) bool { return c.head == head }
		pick = slices.IndexFunc(t.inputs, match)
	}
	if pick < 0 {
		return turnInput{}, false, false
	}
	in, sure = t.inputs[pick], true
	for i, c := range t.inputs {
		if i != pick && match(c) && (c.tag != in.tag || c.steer != in.steer || c.mixed != in.mixed) {
			sure = false
		}
	}
	t.inputs = append(t.inputs[:pick], t.inputs[pick+1:]...)
	return in, true, sure
}

// onMessageStartLocked 处理 message_start：assistant 消息开始新的一批注入；user 输入按 inputs 认领，定出当前标签。
// 调用方持有 t.mu。
func (s *Service) onMessageStartLocked(t *thread, line []byte) {
	if t.kind == KindWork && len(t.inputs)+len(t.readTags) == 0 {
		return
	}
	var f struct {
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(line, &f) != nil {
		return
	}
	var h struct {
		Role     string `json:"role"`
		Steering bool   `json:"steering"`
	}
	if json.Unmarshal(f.Message, &h) != nil {
		return
	}
	switch h.Role {
	case "assistant":
		t.groupInputs, t.finalReply = 0, ""
		return
	case "user":
	default:
		// 注入的 custom / developer 消息（附件说明、后台任务结果等）不改归属
		return
	}
	t.groupInputs++
	_, text := messageText(f.Message)
	in, ok, sure := takeInputLocked(t, text)
	s.interimReplyLocked(t, in.tag, ok && sure)
	if t.kind == KindWork || !ok || !sure || in.steer || in.mixed || h.Steering || t.groupInputs > 1 {
		t.turnTag = ""
		return
	}
	t.turnTag = in.tag
}

// resetTurnTagLocked 让当前标签归属不明；dropInputs 为真时另清空登记（session_settled、agent 退出：已没有排队的消息）。
// 调用方持有 t.mu。
func resetTurnTagLocked(t *thread, dropInputs bool) {
	t.turnTag, t.groupInputs, t.finalReply = "", 0, ""
	if dropInputs {
		t.inputs, t.readTags = nil, nil
	}
}

// onRunEndLocked 处理 agent_end：yield（终态，或 yielded 为真）之后的 run 只会是新的 user 输入（另行认领）或 omp 自己的
// 后续工作（归属不明），当前标签清空；重试、压缩等不 yield 的 agent_end 保留。调用方持有 t.mu。
func onRunEndLocked(t *thread, line []byte) {
	if t.kind == KindWork && len(t.readTags) == 0 {
		return
	}
	var f struct {
		IsTerminal *bool `json:"isTerminal"`
		Yielded    *bool `json:"yielded"`
	}
	if json.Unmarshal(line, &f) != nil {
		return
	}
	yielded := f.IsTerminal == nil || *f.IsTerminal
	if f.Yielded != nil {
		yielded = yielded || *f.Yielded
	}
	if yielded {
		resetTurnTagLocked(t, false)
		t.readTags = nil
	}
}
