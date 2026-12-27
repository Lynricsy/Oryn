package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/omprpc"
)

// 谁中止了回合（TurnEvent.Stop），以及 Space 协调者中止自己派出的线程（StopTurn，M56 G1）。
//
// 核对之后、中止到达之前，agent 可能已经开始执行排队的下一条消息，所以中止带着回合标识，由 agent 在进程里再比一次，一致才
// 停，并在转录里留一条主人看得到的记录。Core 自己发放标识时（runturn.go）发带 orynTurn 的 abort，它同时让循环与目标模式停止
// 续跑；旧 Core 经 oryn_tool_call 调 oryn-orb.ts 的隐藏工具 oryn_stop_turn，标识是 turnKey。扩展里的中止停不住循环模式：
// 报告已停止之后它又会自己开始下一轮，所以旧 Core 上开着循环或目标模式的线程不停，请主人来停。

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
	CodeAutoContinues    = "auto_continues"    // 旧 Core 上开着循环或目标模式，停了也会自己续跑
)

const (
	stopTurnTool = "oryn_stop_turn"
	// stopNoticeType 是中止记录的条目类型（同 oryn-orb.ts）
	stopNoticeType = "oryn-coordinator-stop"
	cmdToolCall    = "oryn_tool_call"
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
	"queue_edit": true, "queue_move": true, "btw_inject": true, "btw_steer": true, "resume_after_ask_reanswer": true,
}

// noteOriginLocked 在命令写到 agent 流之后记下是谁在中止。调用方持有 t.mu。
func noteOriginLocked(t *thread, typ string, p *pendingCmd) {
	origin := originUser
	if p != nil {
		origin = p.origin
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
	by := Stopper{Kind: kind}
	if p != nil && p.stop != nil && p.stop.by != (Stopper{}) {
		by = p.stop.by
	}
	if t.addStopLocked(by) && p != nil && p.stop != nil {
		p.stop.noted = by
	}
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
	t.autoActive, t.segMsgs = false, false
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
// 来源的回合一律拒绝；核对后换了回合时不中止，回 turn_changed。cancelled 非空表示回合已自己结束，取消的是目标或循环
// （goal / loop）排好的下一轮。
func (s *Service) StopTurn(ctx context.Context, threadID string, p StopTurnParams) (stopped bool, cancelled string, err error) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return false, "", err
	}
	t.mu.Lock()
	cmd, err := s.stopTurnLocked(t, p, false)
	t.mu.Unlock()
	if errors.Is(err, errCheckModes) {
		if err := s.refuseAutoContinue(ctx, t); err != nil {
			return false, "", err
		}
		t.mu.Lock()
		cmd, err = s.stopTurnLocked(t, p, true)
		t.mu.Unlock()
	}
	if err != nil {
		return false, "", err
	}
	if cmd == nil {
		return false, "", s.refuseIfContinuing(ctx, t)
	}
	env, data, err := s.awaitCall(ctx, t, cmd.id, cmd.typ, cmd.ch)
	if cmd.typ == cmdAbort {
		switch code := env.Code; {
		case err == nil:
			var r abortData
			_ = json.Unmarshal(data, &r)
			return true, r.Cancelled, nil
		case code == CodeTurnEnded:
			return false, "", nil
		case code == CodeTurnChanged:
			return false, "", errTurnMovedOn()
		}
		return false, "", err
	}
	if err != nil {
		if strings.Contains(env.ErrorText(), "Unknown tool") {
			return false, "", errf(CodeAgentOutdated, "the agent of this thread was started before stopping was supported; it can be stopped after its agent restarts")
		}
		return false, "", err
	}
	switch stopOutcome(data) {
	case "stopped":
		return true, "", nil
	case "idle":
		return false, "", nil
	case "changed":
		return false, "", errTurnMovedOn()
	}
	return false, "", errf("agent_error", "the agent did not confirm the stop")
}

// refuseIfContinuing 在说「没有在跑」之前向 Core 确认一次：上一轮刚结束、自动续跑还没报出来时，它马上又会自己开始。
func (s *Service) refuseIfContinuing(ctx context.Context, t *thread) error {
	t.mu.Lock()
	ask := t.turnCore && t.agentReady() && !orbSuspended(s.orbState(t.orbID))
	t.mu.Unlock()
	if !ask {
		return nil
	}
	_, data, err := s.call(ctx, t, []byte(`{"type":"get_state"}`))
	if err != nil {
		return err
	}
	var st struct {
		Turn *string  `json:"orynTurn"`
		Next nextTurn `json:"orynNext"`
	}
	_ = json.Unmarshal(data, &st)
	switch {
	case st.Turn != nil:
		return errTurnMovedOn()
	case st.Next.ID != "":
		return errContinuesByItself(st.Next.Kind)
	}
	return nil
}

func errContinuesByItself(mode string) error {
	return errf(CodeTurnUnknown, "no turn is running right now, but this thread's "+mode+" mode is about to start the next one by itself; nothing was stopped, and only the owner can stop it in the thread")
}

func errTurnMovedOn() error {
	return errf(CodeTurnChanged, "the thread moved on to another turn in the meantime; nothing was stopped")
}

// errCheckModes 表示下发之前要先查循环与目标模式（旧 Core）。
var errCheckModes = errors.New("check loop and goal mode first")

// refuseAutoContinue 在旧 Core 上开着循环或目标模式时拒绝：那里的中止不关掉续跑。
func (s *Service) refuseAutoContinue(ctx context.Context, t *thread) error {
	for _, typ := range []string{"get_loop_mode", "get_goal"} {
		frame, _ := json.Marshal(map[string]string{"type": typ})
		env, data, err := s.call(ctx, t, frame)
		if err != nil {
			if strings.Contains(env.ErrorText(), "Unknown command") {
				continue // 没有这个模式的 Core
			}
			return err
		}
		var mode struct {
			Enabled bool   `json:"enabled"`
			State   string `json:"state"`
			Status  string `json:"status"`
		}
		_ = json.Unmarshal(data, &mode)
		if mode.Enabled && mode.State != "paused" && mode.Status != "paused" {
			return errf(CodeAutoContinues, "nothing was stopped: this thread is running in loop or goal mode, and in its environment (created before the upgrade) a stop from here may not keep it from starting another turn by itself; ask the owner to stop it in the thread")
		}
	}
	return nil
}

type sentStop struct {
	id, typ string
	ch      chan json.RawMessage
}

const cmdAbort = "abort"

// cmdAbortRetry 停掉眼前这次模型请求的自动重试。
const cmdAbortRetry = "abort_retry"

// stopTurnLocked 核对并下发；没有进行中的回合时返回 nil。旧 Core 上没查过模式（modesChecked 为假）时不下发，返回
// errCheckModes。调用方持有 t.mu。
func (s *Service) stopTurnLocked(t *thread, p StopTurnParams, modesChecked bool) (*sentStop, error) {
	if t.kind != KindWork || t.spaceID != p.SpaceID {
		return nil, errf("forbidden", "the thread is no longer in this Space")
	}
	next := t.turn.continues
	if t.state != StateWorking && t.state != StateAwaitingInput && next == "" {
		return nil, nil
	}
	if !t.agentReady() || t.unsynced || orbSuspended(s.orbState(t.orbID)) {
		return nil, errf(CodeAgentUnavailable, "the thread's agent cannot be reached right now; nothing was stopped")
	}
	switch source := t.sourceLocked(); {
	case source == sourceOwner:
		return nil, errf(CodeOwnerTurn, "the owner is working in this thread themselves; only they can stop this turn")
	case source != sourceAuto && next != "":
		// 线程静止之后由循环自己开始的回合来源不明，它的下一轮协调者也停不了
		return nil, errContinuesByItself(next)
	case source != sourceAuto || (t.turnKey == 0 && next == ""):
		return nil, errf(CodeTurnUnknown, "it is not known who started the current turn, so it was not stopped; the owner can stop it in the thread")
	}
	if !t.turn.core && !modesChecked {
		return nil, errCheckModes
	}
	if err := p.Admit(); err != nil {
		return nil, err
	}
	by := Stopper{Kind: StoppedByCoordinator, Conversation: p.Conversation}
	cmd := &sentStop{id: s.newCmdID(), typ: cmdAbort, ch: make(chan json.RawMessage, 1)}
	pending := &pendingCmd{origin: originAuto, internal: cmd.ch, stops: true}
	var msg map[string]any
	if t.turn.core {
		// 写出时再核对一次、带上 orynTurn，并记下中止者（没有中止成时撤掉），同主人的停止
		pending.stop = &stopBind{turn: t.turn.id, by: by}
		pending.after = func(t *thread, env omprpc.Envelope, _ json.RawMessage) {
			if env.OK() {
				t.releaseQueue = true
				s.releaseQueueLocked(t)
			}
		}
		msg = map[string]any{"orynNotice": map[string]any{
			"customType": stopNoticeType,
			"content":    fmt.Sprintf("Space「%s」的协调者中止了本回合。\n原因：%s", p.SpaceName, p.Reason),
			"details":    map[string]string{"space": p.SpaceName, "reason": p.Reason},
		}}
	} else {
		cmd.typ = cmdToolCall
		msg = map[string]any{"callId": ids.New("stop"), "toolName": stopTurnTool,
			"arguments": map[string]any{"turn": t.turnKey, "space": p.SpaceName, "reason": p.Reason}}
		// 先记中止者：回合的终态可能先于应答到达；没有中止成时在应答里撤掉
		added := t.addStopLocked(by)
		pending.after = func(t *thread, env omprpc.Envelope, data json.RawMessage) {
			if env.OK() && stopOutcome(data) == "stopped" {
				t.releaseQueue = true
				s.releaseQueueLocked(t)
			} else if added {
				t.stops = slices.DeleteFunc(t.stops, func(st Stopper) bool { return st == by })
			}
		}
	}
	msg["type"], pending.cmdType = cmd.typ, cmd.typ
	frame, _ := json.Marshal(msg)
	frame, err := omprpc.SetID(frame, cmd.id)
	if err != nil {
		return nil, err
	}
	if err := s.enqueueLocked(t, frame, pending); err != nil {
		return nil, err
	}
	return cmd, nil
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
	s.promoteLocked(t, q.FollowUp[0].Text)
}

// promoteLocked 把 Core 排队区里正文为 text 的 follow-up 提升为插话。调用方持有 t.mu。
func (s *Service) promoteLocked(t *thread, text string) {
	const promote = "promote_queued_message"
	frame, _ := json.Marshal(map[string]string{"type": promote, "message": text})
	if err := s.enqueueLocked(t, frame, &pendingCmd{cmdType: promote, origin: originAuto}); err != nil {
		slog.Warn("threads: 提升排队的消息失败", "thread", t.id, "err", err)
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
