package threads

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/omprpc"
)

// 谁中止了回合（TurnEvent.Stop），以及 Space 协调者中止自己派出的线程（StopTurn，M56 G1）。
//
// omp 的 abort 不带回合标识：核对之后、abort 到达之前，agent 可能已经开始执行排队的下一条消息。StopTurn 因此不发 abort，
// 而是经 oryn_tool_call 调 oryn-orb.ts 的隐藏工具 oryn_stop_turn，带上控制面核对的那个回合的标识（turnKey）；扩展在 agent
// 进程里再比一次，一致才中止，并在转录里留一条主人看得到的记录。

// 中止者的种类；零值 = 来源不明（控制面重启过、帧有缺口，或不是经控制面中止的）。
const (
	StoppedByOwner       = "owner"
	StoppedByCoordinator = "coordinator"
	StoppedByAssistant   = "assistant"
	StoppedBySystem      = "system"
)

// Stopper 是中止回合的一方；Conversation 只有协调者中止时才有，是那个协调对话的 id。
type Stopper struct{ Kind, Conversation string }

// StopTurn 的错误码。
const (
	CodeOwnerTurn        = "owner_turn"        // 这段活动里有主人亲自发的消息或命令
	CodeTurnUnknown      = "turn_unknown"      // 认不出当前回合是谁开的
	CodeTurnChanged      = "turn_changed"      // 核对之后换了回合，没有中止
	CodeAgentUnavailable = "agent_unavailable" // agent 连不上
	CodeAgentOutdated    = "agent_outdated"    // orb 里的扩展还没有 oryn_stop_turn
)

const (
	stopTurnTool = "oryn_stop_turn"
	cmdToolCall  = "oryn_tool_call"
)

// abortCommands 是中止当前回合的命令（abort_bash、abort_subagent 等只停一部分，不算）。
var abortCommands = map[string]bool{
	"abort": true, "abort_and_prompt": true, "abort_and_restore_queue": true, "abort_and_deliver_queue": true,
}

// ownerTurnCommands 是消息命令之外、主人发出就说明他正在推进这条线程的命令。
var ownerTurnCommands = map[string]bool{
	"resume": true, "retry": true, "goal": true, "set_goal": true, "guided_goal": true, "set_loop_mode": true,
	"set_plan_mode": true, "plan_approval": true, "handoff": true, "compact": true, "bash": true, "eval": true,
	"steer_subagent": true, "promote_queued_message": true, "abort_and_deliver_queue": true,
}

// noteOriginLocked 在命令写到 agent 流之后记下它对「谁在推进、谁在中止」的影响。调用方持有 t.mu。
func noteOriginLocked(t *thread, typ string, p *pendingCmd) {
	origin := originUser
	if p != nil {
		origin = p.origin
	}
	if origin == originUser && ownerTurnCommands[typ] {
		t.ownerSeg = true
	}
	if !abortCommands[typ] || t.state != StateWorking && t.state != StateAwaitingInput {
		return
	}
	kind := StoppedByOwner
	switch origin {
	case originAssistant:
		kind = StoppedByAssistant
	case originAuto:
		kind = StoppedBySystem
	}
	t.addStopLocked(Stopper{Kind: kind})
}

// addStopLocked 记下这段活动里的一次中止；同一方已经记过时返回 false。调用方持有 t.mu。
func (t *thread) addStopLocked(by Stopper) bool {
	if slices.Contains(t.stops, by) {
		return false
	}
	t.stops = append(t.stops, by)
	return true
}

// stopOfLocked 给出以 status 结束的投递的中止者。排队的投递要等队列排空才成批结算，对不上是哪一次中止：同一段活动里有
// 不同的中止者时按来源不明。调用方持有 t.mu。
func (t *thread) stopOfLocked(status string) Stopper {
	if status != TurnAborted || len(t.stops) != 1 {
		return Stopper{}
	}
	return t.stops[0]
}

// resetSegmentLocked 在一段活动结束（session_settled、agent 退出）时清空它的来源记录。调用方持有 t.mu。
func resetSegmentLocked(t *thread) {
	t.autoActive, t.segMsgs, t.ownerSeg = false, false, false
	t.turnKey, t.stops, t.releaseQueue = 0, nil, false
}

// noteTurnKeyLocked 记下工作线程当前回合的标识：最近一条 user / custom 输入的时间戳（每条输入各不相同）。oryn-orb.ts 的
// registerStopTurn 按同一规则记。调用方持有 t.mu。
func noteTurnKeyLocked(t *thread, line []byte) {
	if t.kind != KindWork {
		return
	}
	var f struct {
		Message struct {
			Role      string `json:"role"`
			Timestamp int64  `json:"timestamp"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &f) == nil && (f.Message.Role == "user" || f.Message.Role == "custom") {
		t.turnKey = f.Message.Timestamp
	}
}

// clearTurnKeyLocked 在 yield 的 agent_end 之后忘掉回合标识：之后的 run 由新的输入开始。调用方持有 t.mu。
func clearTurnKeyLocked(t *thread, line []byte) {
	var f agentEndFrame
	if t.turnKey == 0 || json.Unmarshal(line, &f) != nil {
		return
	}
	yielded := f.IsTerminal == nil || *f.IsTerminal
	if f.Yielded != nil {
		yielded = *f.Yielded
	}
	if yielded {
		t.turnKey = 0
	}
}

// StopTurnParams 是协调者的一次中止。
type StopTurnParams struct {
	// Conversation 是协调对话；SpaceID / SpaceName 是它的 Space：下发时线程必须仍在其中。
	Conversation, SpaceID, SpaceName string
	// Reason 写进线程的转录（纯文本，调用方已脱敏）。
	Reason string
	// Admit 在全部核对通过、下发之前调用（持有线程锁）；返回错误则不下发。
	Admit func() error
}

// StopTurn 中止工作线程正在进行的回合，不动排队的消息。没有进行中的回合时返回 stopped = false。主人参与过的活动、认不出
// 来源的回合一律拒绝；核对后换了回合时不中止，回 turn_changed。
func (s *Service) StopTurn(ctx context.Context, threadID string, p StopTurnParams) (stopped bool, err error) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return false, err
	}
	t.mu.Lock()
	id, ch, err := s.stopTurnLocked(t, p)
	t.mu.Unlock()
	if err != nil || ch == nil {
		return false, err
	}
	env, data, err := s.awaitCall(ctx, t, id, cmdToolCall, ch)
	if err != nil {
		if strings.Contains(env.ErrorText(), "Unknown tool") {
			return false, errf(CodeAgentOutdated, "the agent of this thread was started before stopping was supported; it can be stopped after its agent restarts")
		}
		return false, err
	}
	switch stopOutcome(data) {
	case "stopped":
		return true, nil
	case "idle":
		return false, nil
	case "changed":
		return false, errf(CodeTurnChanged, "the thread moved on to another turn in the meantime; nothing was stopped")
	}
	return false, errf("agent_error", "the agent did not confirm the stop")
}

// stopTurnLocked 核对并下发；没有进行中的回合时 ch 为 nil。调用方持有 t.mu。
func (s *Service) stopTurnLocked(t *thread, p StopTurnParams) (id string, ch chan json.RawMessage, err error) {
	if t.kind != KindWork || t.spaceID != p.SpaceID {
		return "", nil, errf("forbidden", "the thread is no longer in this Space")
	}
	if t.state != StateWorking && t.state != StateAwaitingInput {
		return "", nil, nil
	}
	if !t.agentReady() || t.unsynced || orbSuspended(s.orbState(t.orbID)) {
		return "", nil, errf(CodeAgentUnavailable, "the thread's agent cannot be reached right now; nothing was stopped")
	}
	switch {
	case t.ownerSeg || t.segMsgs && !t.autoOnly || t.ownerMessageWaitingLocked():
		return "", nil, errf(CodeOwnerTurn, "the owner is working in this thread themselves; only they can stop this turn")
	case !t.segMsgs || t.turnKey == 0:
		return "", nil, errf(CodeTurnUnknown, "it is not known who started the current turn, so it was not stopped; the owner can stop it in the thread")
	}
	if err := p.Admit(); err != nil {
		return "", nil, err
	}
	by := Stopper{Kind: StoppedByCoordinator, Conversation: p.Conversation}
	frame, _ := json.Marshal(map[string]any{
		"type": cmdToolCall, "callId": ids.New("stop"), "toolName": stopTurnTool,
		"arguments": map[string]any{"turn": t.turnKey, "space": p.SpaceName, "reason": p.Reason},
	})
	id = s.newCmdID()
	if frame, err = omprpc.SetID(frame, id); err != nil {
		return "", nil, err
	}
	ch = make(chan json.RawMessage, 1)
	// 先记中止者：回合的终态可能先于应答到达；没有中止成时在应答里撤掉
	added := t.addStopLocked(by)
	cmd := &pendingCmd{cmdType: cmdToolCall, origin: originAuto, internal: ch, after: func(t *thread, env omprpc.Envelope, data json.RawMessage) {
		if env.OK() && stopOutcome(data) == "stopped" {
			t.releaseQueue = true
			s.releaseQueueLocked(t)
		} else if added {
			t.stops = slices.DeleteFunc(t.stops, func(st Stopper) bool { return st == by })
		}
	}}
	if err := s.enqueueLocked(t, frame, cmd); err != nil {
		return "", nil, err
	}
	return id, ch, nil
}

// ownerMessageWaitingLocked 报告主人已经发了消息、但还没下发给 agent（例如在等附件投递）。调用方持有 t.mu。
func (t *thread) ownerMessageWaitingLocked() bool {
	return slices.ContainsFunc(t.msgOrder, func(sl *msgSlot) bool { return sl.p == nil || sl.p.origin == originUser })
}

// releaseQueueLocked 放行中止后停住的队列：Core 把中止当作用户打断，排队的 follow-up 要等下一次输入才执行。把第一条提升为
// steer，它开始的 run 会接着执行其余的；队列里已有 steer 时 Core 自己会继续。中止可能落在 Core 取走下一条、还没开始执行的
// 时候：那时队列看着是空的，随后 Core 把它退回队列，所以在下一个 run 开始之前，队列每次变化都再试。调用方持有 t.mu。
func (s *Service) releaseQueueLocked(t *thread) {
	if !t.releaseQueue {
		return
	}
	var q struct {
		Steering []json.RawMessage `json:"steering"`
		FollowUp []struct {
			Text string `json:"text"`
		} `json:"followUp"`
	}
	if json.Unmarshal(t.live.Queue, &q) != nil || len(q.Steering)+len(q.FollowUp) == 0 {
		return
	}
	t.releaseQueue = false
	if len(q.Steering) > 0 {
		return
	}
	const promote = "promote_queued_message"
	frame, _ := json.Marshal(map[string]string{"type": promote, "message": q.FollowUp[0].Text})
	if err := s.enqueueLocked(t, frame, &pendingCmd{cmdType: promote, origin: originAuto}); err != nil {
		slog.Warn("threads: 中止后放行排队的消息失败", "thread", t.id, "err", err)
	}
}

// stopOutcome 取 oryn_stop_turn 的结果：stopped / idle / changed；读不出为空串。
func stopOutcome(data json.RawMessage) string {
	var d struct {
		Result struct {
			Details struct {
				Outcome string `json:"outcome"`
			} `json:"details"`
		} `json:"result"`
	}
	_ = json.Unmarshal(data, &d)
	return d.Result.Details.Outcome
}
