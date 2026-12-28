package threads

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
)

// 工作线程当前这段活动（从静止到下一次静止）的来源，只供 StopTurn 判断主人有没有参与。规则只有一条：确知从静止开始的
// 每条输入都是自动的，才算自动；其余一律不能中止。
//
// 来源跟着消息走，不看事件先后：消息命令下发时登记正文与来源，agent 读到它（message_start，role = user）时按正文认回来，
// 这时才并入 t.source。source 只升不降（自动 < 不明 < 主人），静止时清空；登记里还没开始执行的不随静止清掉，所以主人的消息
// 撞上上一轮迟到的 session_settled 时仍算数。

// inputSource 是一条输入或一段活动的来源，按「有多不能中止」排序，合并取大。
type inputSource int

const (
	sourceNone    inputSource = iota // 静止，还没有输入
	sourceAuto                       // 全部是自动投递
	sourceUnknown                    // 分不清主人有没有参与
	sourceOwner                      // 主人参与过
)

// waitingInput 是一条已下发、还没看到开始执行的命令。
type waitingInput struct {
	cmdID  string
	source inputSource
	// text 为真时按正文认领（sum 是全文的 SHA-256，head 是首行）；为假是没有正文的推进类命令（resume 等），由下一个 run 认领。
	text bool
	sum  [32]byte
	head string
	// answered：Core 已受理。静止只可能是它之前那一轮的，所以受理过的登记至多再留过一次静止（settled）。
	answered, settled bool
}

// noteInputLocked 在命令写到 agent 流之后登记它的来源。调用方持有 t.mu。
func noteInputLocked(t *thread, typ, id string, frame []byte, p *pendingCmd) {
	if t.kind != KindWork {
		return
	}
	source := sourceOwner
	switch {
	case p != nil && p.source != sourceNone:
		source = p.source
	case p != nil && p.origin != originUser:
		source = sourceAuto
	}
	in := waitingInput{cmdID: id, source: source, text: messageCommands[typ]}
	switch {
	case in.text:
		var m struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(frame, &m)
		in.sum, in.head = sha256.Sum256([]byte(m.Message)), inputHead(m.Message)
	case source != sourceOwner || !ownerTurnCommands[typ]:
		return
	case t.source != sourceNone:
		t.source = sourceOwner
	}
	answerInputLocked(t, id, false) // 流断开时没写出去的命令会重新下发
	if len(t.waiting) >= maxTurnInputs {
		t.source = max(t.source, t.waiting[0].source)
		t.waiting = t.waiting[1:]
	}
	t.waiting = append(t.waiting, in)
}

// answerInputLocked 记下命令的应答：没被受理、或 omp 本地处理的不会开始执行，撤掉登记。调用方持有 t.mu。
func answerInputLocked(t *thread, id string, runs bool) {
	i := slices.IndexFunc(t.waiting, func(in waitingInput) bool { return in.cmdID == id })
	switch {
	case i < 0:
	case runs:
		t.waiting[i].answered = true
	default:
		t.waiting = slices.Delete(t.waiting, i, i+1)
	}
}

// finishInputLocked 处理 prompt_result：这条命令引起的执行都已结束。正文被 omp 改写得认不出（技能、模板命令）的在这里收回，
// 来源并入当前这段活动。调用方持有 t.mu。
func finishInputLocked(t *thread, line []byte) {
	var f struct {
		ID string `json:"id"`
	}
	if len(t.waiting) == 0 || json.Unmarshal(line, &f) != nil {
		return
	}
	if i := slices.IndexFunc(t.waiting, func(in waitingInput) bool { return in.cmdID == f.ID }); i >= 0 {
		t.source = max(t.source, t.waiting[i].source)
		t.waiting = slices.Delete(t.waiting, i, i+1)
	}
}

// beginRunLocked 处理 agent_start：没有正文的推进类命令由这个 run 认领。调用方持有 t.mu。
func beginRunLocked(t *thread) {
	t.waiting = slices.DeleteFunc(t.waiting, func(in waitingInput) bool {
		if !in.text {
			t.source, t.sourceSeen = max(t.source, in.source), true
		}
		return !in.text
	})
}

// beginInputLocked 处理 message_start。user 输入按正文认领：先比全文，omp 改写过正文时比首行；几条都对得上时取其中来源
// 最大的，都对不上按不明。这段活动里还没有认出过输入，模型就开始回复（omp 自己开始的 run），也按不明。调用方持有 t.mu。
func beginInputLocked(t *thread, line []byte) {
	if t.kind != KindWork {
		return
	}
	var f struct {
		Message json.RawMessage `json:"message"`
	}
	var h struct {
		Role string `json:"role"`
	}
	if json.Unmarshal(line, &f) != nil || json.Unmarshal(f.Message, &h) != nil {
		return
	}
	switch h.Role {
	case "user":
		_, text := messageText(f.Message)
		t.source = max(t.source, takeWaitingLocked(t, text))
	case "assistant":
		if t.sourceSeen {
			return
		}
		t.source = max(t.source, sourceUnknown)
	default:
		return
	}
	t.sourceSeen = true
}

// takeWaitingLocked 认领正文是 text 的登记，返回它的来源。调用方持有 t.mu。
func takeWaitingLocked(t *thread, text string) inputSource {
	sum, head := sha256.Sum256([]byte(text)), inputHead(text)
	for _, match := range []func(waitingInput) bool{
		func(in waitingInput) bool { return in.text && in.sum == sum },
		func(in waitingInput) bool { return in.text && in.head == head },
	} {
		first := slices.IndexFunc(t.waiting, match)
		if first < 0 {
			continue
		}
		source := sourceNone
		for _, in := range t.waiting {
			if match(in) {
				source = max(source, in.source)
			}
		}
		t.waiting = slices.Delete(t.waiting, first, first+1)
		return source
	}
	return sourceUnknown
}

// restSourceLocked 在线程静止时（session_settled，或重新同步得知静止）清空来源；还没开始执行的登记留着。调用方持有 t.mu。
func restSourceLocked(t *thread) {
	t.source, t.sourceSeen = sourceNone, false
	t.waiting = slices.DeleteFunc(t.waiting, func(in waitingInput) bool { return in.settled })
	for i := range t.waiting {
		t.waiting[i].settled = t.waiting[i].answered
	}
}

// loseSourceLocked 在看不全输入时（控制面重启时回合正在跑、丢过帧）标为不明；丢掉的应答不会再来，登记都按受理过算。
// 调用方持有 t.mu。
func loseSourceLocked(t *thread) {
	t.source = max(t.source, sourceUnknown)
	for i := range t.waiting {
		t.waiting[i].answered = true
	}
}

// interruptedSourceLocked 是被崩溃打断的回合的来源，由自动续跑继承；没有记录时为不明。调用方持有 t.mu。
func interruptedSourceLocked(t *thread) inputSource {
	if s := t.sourceLocked(); s != sourceNone {
		return s
	}
	return sourceUnknown
}

// sourceLocked 是这段活动的来源，算上已受理、还没开始执行的消息：在 agent 那边排队的、还没下发的、等附件投递的、搬迁期间
// 暂持的。调用方持有 t.mu。
func (t *thread) sourceLocked() inputSource {
	s := t.source
	for _, in := range t.waiting {
		s = max(s, in.source)
	}
	for _, p := range t.pending {
		if !p.sent && p.origin == originUser && messageCommands[p.cmdType] {
			s = sourceOwner
		}
	}
	for _, sl := range t.msgOrder {
		if !sl.ready || sl.p == nil || sl.p.origin == originUser {
			s = sourceOwner
		}
	}
	for _, h := range t.swapHeld {
		switch {
		case h.p == nil:
			s = max(s, sourceUnknown)
		case h.p.origin == originUser:
			s = sourceOwner
		}
	}
	return s
}
