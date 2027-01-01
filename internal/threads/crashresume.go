package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 回合中途崩溃（issue #9）：orbd 报 exited{restartsLeft, interrupted} 时，它已在会话里给悬挂的工具调用补了出错结果、
// 写了崩溃提示（oryn-agent-crash）。控制面在这里决定接下来怎么办：
//   - 自动续跑（设置开启、工作线程、还会重启、这段活动里还没续跑过）：被打断回合的标签先不结算，等重启的 agent 就绪后
//     投递一条 Oryn 自动消息让它接着跑，标签随续跑的回合结算；重启间隙线程仍算 working。
//   - 否则：带标签的投递以 error / agent_crashed 结算，线程进入 error（Thread.error 的 agent_crashed），
//     转录里的崩溃提示给主人手动继续的入口。下一个 agent_start 清除。

// crashErrorReason 是被崩溃打断的回合的 TurnEvent.Error。
const crashErrorReason = "agent_crashed"

// crashResume 是排定的一次自动续跑：崩溃时的退出码与 stderr 尾（只用于续跑作罢时的 Thread.error）、被打断回合的投递标签。
type crashResume struct {
	exitCode int
	stderr   string
	tags     []string
	source   inputSource // 被打断回合的来源（segsource.go）
}

// crashResumeHead 是续跑消息的开头。
const crashResumeHead = "[Oryn auto-resume · automatic]"

// crashResumeMessage 是自动续跑投递给 agent 的消息；首行是 Oryn 自动消息的固定格式（前端据此渲染成事件卡）。
// 它是一条普通 user 消息，公开分享原样可见：只用固定文案与退出码，不带 stderr（stderr 只在私有视图的崩溃提示里）。
func crashResumeMessage(exitCode int) string {
	return fmt.Sprintf(crashResumeHead+" The agent process crashed (exit code %d) and was restarted; resuming the interrupted turn.\n\n", exitCode) +
		"The previous turn was cut short when the agent process exited unexpectedly. Tool calls that were still running " +
		"lost their results and may have partially executed; the crash notice above has the details. Before continuing, check " +
		"the actual state the interrupted step left behind (background jobs, leftover processes, half-written files), then carry " +
		"on with the task from where it stopped. If the crash looks environmental (for example the process or memory limit was " +
		"exhausted), deal with that first instead of repeating the same step."
}

// takeTurnTagsLocked 取走仍在跟踪的带标签投递（等 prompt_result 的回合、steer、已下发未应答的消息命令）的标签，
// 让随后的 endProcLocked 不再结算它们。调用方持有 t.mu。
func takeTurnTagsLocked(t *thread) []string {
	var tags []string
	for _, ref := range t.turns {
		if ref.tag != "" {
			tags = append(tags, ref.tag)
		}
	}
	tags = append(tags, t.steers...)
	t.turns, t.steers = nil, nil
	for _, p := range t.pending {
		if p.sent && p.tag != "" && messageCommands[p.cmdType] {
			tags = append(append(tags, p.tag), p.extraTags...)
			p.tag, p.extraTags = "", nil
		}
	}
	return tags
}

// settleCrashTagsLocked 以 error / agent_crashed 结算被崩溃打断的回合的标签。调用方持有 t.mu。
func (s *Service) settleCrashTagsLocked(t *thread, tags []string) {
	for _, tag := range tags {
		s.endTurn(t.id, TurnEvent{Tag: tag, Status: TurnError, Error: crashErrorReason})
	}
}

// markCrashedLocked 让线程进入 error（Thread.error 的 agent_crashed）。调用方持有 t.mu。
func (s *Service) markCrashedLocked(t *thread, exitCode int, stderr string) {
	detail := strconv.Itoa(exitCode)
	e := &apigen.ThreadError{Kind: apigen.AgentCrashed, Reason: strings.TrimSpace(stderr), Detail: &detail}
	s.mu.Lock()
	s.agentCrash[t.id] = e
	s.mu.Unlock()
	t.live.SetCrashed(true)
}

// clearCrashLocked 清除 agent_crashed（新回合开始）。调用方持有 t.mu。
func (s *Service) clearCrashLocked(t *thread) {
	t.live.SetCrashed(false)
	s.mu.Lock()
	delete(s.agentCrash, t.id)
	s.mu.Unlock()
}

// agentCrashError 返回线程的 agent_crashed 错误；没有时为 nil。
func (s *Service) agentCrashError(id string) *apigen.ThreadError {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.agentCrash[id]
}

// dropCrashResumeLocked 放弃排定但还没投出去的续跑（进程又退出了：就绪前又崩、重启用尽、被停止；或线程删除）：
// 被打断回合的标签按 agent_crashed 结算，线程进入 agent_crashed。调用方持有 t.mu。
func (s *Service) dropCrashResumeLocked(t *thread) {
	r := t.crashResume
	if r == nil {
		return
	}
	t.crashResume = nil
	s.settleCrashTagsLocked(t, r.tags)
	s.markCrashedLocked(t, r.exitCode, r.stderr)
}

// onAgentCrashedLocked 处理 orbd 报来的崩溃退出（exited 带 restartsLeft）：p.Interrupted = 退出时在回合中；
// autoResume = 设置允许自动续跑。必须在 endProcLocked 之前调用（要先取走被打断回合的标签）。返回 endProcLocked 结算
// 其余投递用的原因，以及要排定的续跑（非 nil 时调用方在 endProcLocked 之后赋给 t.crashResume）。调用方持有 t.mu。
func (s *Service) onAgentCrashedLocked(t *thread, p apigen.LinkCtlAgentStatusParams, autoResume bool) (string, *crashResume) {
	s.dropCrashResumeLocked(t)
	if p.Interrupted == nil || !*p.Interrupted {
		return "agent_exited", nil
	}
	exitCode := -1
	if p.ExitCode != nil {
		exitCode = *p.ExitCode
	}
	stderr := derefStr(p.StderrTail)
	left := p.RestartsLeft != nil && *p.RestartsLeft > 0
	// 协调对话只接着做被控制面重启打断的一轮：它的 agent 随控制面一起重启
	if autoResume && left && (t.kind == KindWork || !t.procReady) && !t.crashResumed {
		return crashErrorReason, &crashResume{exitCode: exitCode, stderr: stderr, tags: takeTurnTagsLocked(t), source: interruptedSourceLocked(t)}
	}
	s.settleCrashTagsLocked(t, takeTurnTagsLocked(t))
	s.markCrashedLocked(t, exitCode, stderr)
	return crashErrorReason, nil
}

// turnCutLocked 在新进程从头启动时报告有没有一轮被环境突然没了打断（旧进程没报 exited）。控制面自己也重启过时只剩库里的状态，
// 而 working 也可能只是带附件的消息在等环境，再以转录核对。协调对话的 agent 随控制面一起重启，只有这一种；研究员对话由研究运行自己收尾。
// 调用方持有 t.mu。
func (s *Service) turnCutLocked(ctx context.Context, t *thread) bool {
	if t.procReady {
		return t.kind == KindWork && t.live.working && t.began
	}
	if !t.wasBusy {
		return false
	}
	if t.kind == KindWork {
		return s.turnOpen(ctx, t.id)
	}
	in, cut := s.cutTurnLocked(ctx, t)
	return cut && (s.coord == nil || s.coord.ResumesTurn(in.Tag))
}

// CutTurn 报告一条协调对话在控制面重启时有没有一轮做到一半，以及开启它的投递（没有标签的为零值）。
func (s *Service) CutTurn(ctx context.Context, threadID string) (in db.TaggedInput, cut bool) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return in, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return s.cutTurnLocked(ctx, t)
}

func (s *Service) cutTurnLocked(ctx context.Context, t *thread) (in db.TaggedInput, cut bool) {
	if t.procReady || !t.wasBusy || t.research != "" || t.hidden {
		return in, false
	}
	open, input := s.lastTurn(ctx, t.id, true)
	if !open {
		return in, false
	}
	for _, sha := range input {
		in, err := s.st.Q.GetTaggedInputBySha(ctx, db.GetTaggedInputByShaParams{ThreadID: t.id, Sha: sha})
		if err == nil {
			return in, true
		}
		if !errors.Is(err, sql.ErrNoRows) {
			slog.Warn("threads: 查被打断的一轮由哪次投递开启失败", "thread", t.id, "err", err)
			return db.TaggedInput{}, false
		}
	}
	return db.TaggedInput{}, true
}

// procReplacedLocked 在新进程起来时（starting，或它的 agent 流先到）结算没报过 exited 的旧进程：orbd 硬重启时 SIGKILL 不经监督器，
// 新 orbd 也不补报旧进程的终态，旧进程的应答与 prompt_result 不会再来。新进程就绪后的 get_state 给出权威的运行 / 静止状态。
// 正在回合里的按崩溃处理，否则没做完的一轮会显示成已完成。调用方持有 t.mu。
func (s *Service) procReplacedLocked(ctx context.Context, t *thread) {
	cut := s.turnCutLocked(ctx, t)
	if !cut && !t.procReady {
		return
	}
	reason, resume := "agent_exited", (*crashResume)(nil)
	if cut {
		reason, resume = s.onAgentCrashedLocked(t, apigen.LinkCtlAgentStatusParams{Interrupted: new(true), RestartsLeft: new(1)}, s.AgentAutoResume(ctx, t.id))
	}
	s.endProcLocked(t, reason)
	t.crashResume = resume
	t.unsynced = true
}

// turnOpen 报告活动分支上的最后一轮在转录里有没有结束：最后一条消息不是结束回合的 assistant 消息（stopReason 为 toolUse 或空的不算；
// stopDetails 为 pause_turn 的只是进度说明，Core 会接着请求模型）。
func (s *Service) turnOpen(ctx context.Context, threadID string) bool {
	open, _ := s.lastTurn(ctx, threadID, false)
	return open
}

// userInterrupt 是经停止命令中止的回答在会话里的 errorMessage（Core 的 USER_INTERRUPT_LABEL）。
const userInterrupt = "Interrupted by user"

// lastTurn 同 turnOpen。coord 为真时（协调对话）另返回最后一条 user 消息正文的摘要，且中止的回答也算没结束：Core 随控制面正常退出时
// 会先中止在跑的回答再写进会话。被停止的（userInterrupt）与工具让回合就此结束的（details.orynEndTurn）不算。
func (s *Service) lastTurn(ctx context.Context, threadID string, coord bool) (open bool, input []string) {
	fail := func(err error) (bool, []string) {
		slog.Warn("threads: 核对最后一轮是否结束失败", "thread", threadID, "err", err)
		return false, nil
	}
	rq := s.st.Reader()
	seqs, err := s.branchMessages(ctx, threadID)
	if err != nil {
		return fail(err)
	}
	for i := len(seqs) - 1; i >= 0; i-- {
		e, err := rq.ListEntriesBySeqs(ctx, db.ListEntriesBySeqsParams{ThreadID: threadID, Seqs: seqs[i : i+1]})
		if err != nil || len(e) == 0 {
			return fail(err)
		}
		if i == len(seqs)-1 {
			var p struct {
				Message struct {
					assistantHead
					IsError bool `json:"isError"`
					Details struct {
						EndTurn bool `json:"orynEndTurn"`
					} `json:"details"`
				} `json:"message"`
			}
			if err := json.Unmarshal(e[0].Payload, &p); err != nil {
				return fail(err)
			}
			m := p.Message
			open = m.Role != "assistant" || m.StopReason == "" || m.StopReason == "toolUse" || m.StopDetails.Type == "pause_turn" ||
				coord && m.StopReason == "aborted" && m.ErrorMessage != userInterrupt
			if coord && m.Details.EndTurn && !m.IsError {
				open = false
			}
			if !open || !coord {
				return open, nil
			}
		}
		if input = userTextShas(e[0].Payload); input != nil {
			break
		}
	}
	return open, input
}

// branchMessages 是活动分支上全部消息条目的 seq，按先后排列。
func (s *Service) branchMessages(ctx context.Context, threadID string) ([]int64, error) {
	row, err := s.st.Reader().GetThread(ctx, threadID)
	if err != nil {
		return nil, err
	}
	links, err := s.st.MainBranchLinks(ctx, threadID, math.MaxInt64)
	if err != nil {
		return nil, err
	}
	return transcript.BranchSeqs(links, row.LeafEntryID, func(e *transcript.Entry) bool { return e.Type == "message" }), nil
}

// endLostProcLocked 在 orb 停机、失败或删除后补上没报来的退出：机器被强行停掉时 orbd 来不及报 exited。已报过的没有东西可结算。
//   - 停机、删除：进程一定不在了，按普通退出结算。
//   - 失败：可能只是连不上、进程还在跑，只让等结局的一方（定时、协调者）得到结果；其余留到重试之后，新进程起来时再按被打断处理，
//     旧进程还在就接着用。
//
// 调用方持有 t.mu。
func (s *Service) endLostProcLocked(t *thread, orbState string) {
	if orbState == orbStateFailed {
		s.settleCrashTagsLocked(t, takeTurnTagsLocked(t))
		return
	}
	if !t.procReady && !t.unsynced && t.crashResume == nil {
		return
	}
	if t.kind != KindWork && !t.procReady && t.wasBusy {
		return // 协调宿主随控制面一起停过：被打断的一轮等它重新起来再接着做（turnCutLocked）
	}
	s.setAgentStatusLocked(t, apigen.AgentStatusExited)
	s.endProcLocked(t, "agent_exited")
	t.settled, t.unsynced, t.resettle = true, false, false
}

// resumeCrashLocked 在重启的 agent 就绪后投递排定的自动续跑；必须排在 get_state 之后下发（重新同步的快照反映续跑之前
// 的静止状态，不会把续跑回合的标签当作已结束）。ownerFirst = 就绪时队列里已有主人在重启期间发的消息：由它接着对话，
// 不再续跑。调用方持有 t.mu 且 agent 就绪。
func (s *Service) resumeCrashLocked(t *thread, ownerFirst bool) {
	r := t.crashResume
	if r == nil {
		return
	}
	t.crashResume = nil
	if ownerFirst {
		s.settleCrashTagsLocked(t, r.tags)
		return
	}
	id := s.newCmdID()
	frame, _ := json.Marshal(map[string]any{
		"type": "prompt", "id": id, "message": crashResumeMessage(r.exitCode), "streamingBehavior": "followUp",
	})
	p := &pendingCmd{cmdType: "prompt", id: id, origin: originAuto, source: r.source}
	if len(r.tags) > 0 {
		// 第一个标签随续跑的 prompt 结算（prompt_result）；其余的挂在同一条命令上，受理成功后才登记为等终态 agent_end
		// （同 steer）。不能现在就放进 t.steers：前面那次 get_state 的静止快照会把它们当作已结束的回合按 unknown 结算。
		p.tag, p.extraTags = r.tags[0], r.tags[1:]
	}
	t.crashResumed = true
	if err := s.enqueueLocked(t, frame, p); err != nil {
		s.failTagged(t.id, p, crashErrorReason)
		s.markCrashedLocked(t, r.exitCode, r.stderr)
	}
}

// resumeCoveredLocked 报告排着的消息是不是已经会让 agent 接着做，不必再续跑。协调对话常有别的自动消息在等，那些不算，否则被打断的
// 一轮就停在半路。调用方持有 t.mu。
func (t *thread) resumeCoveredLocked() bool {
	if t.kind == KindWork {
		return queuedMessage(t.queue) || len(t.msgOrder) > 0
	}
	covers := func(p *pendingCmd) bool {
		return p != nil && messageCommands[p.cmdType] && (p.origin == originUser || p.ownerReply || strings.HasPrefix(p.tag, RecoveryTagPrefix))
	}
	return slices.ContainsFunc(t.queue, func(f []byte) bool {
		_, id, ok := frameHeader(f)
		return ok && covers(t.pending[id])
	}) || slices.ContainsFunc(t.msgOrder, func(sl *msgSlot) bool { return sl.p == nil || covers(sl.p) })
}

// reopenToolsLocked 在控制面重启后重新连上还在跑的 agent 时，给会话里还没有结果的工具调用补一帧开始：真正的开始帧随旧进程丢了，
// 没有它页面和 Live 都不收之后的输出。不带时刻，页面就不显示时长；结果入库时照常收掉。调用方持有 t.mu。
func (s *Service) reopenToolsLocked(t *thread) {
	seqs, err := s.branchMessages(s.ctx, t.id)
	if err != nil {
		slog.Warn("threads: 读取在跑的工具调用失败", "thread", t.id, "err", err)
		return
	}
	done := map[string]bool{}
	for _, seq := range slices.Backward(seqs) {
		e, err := s.st.Reader().ListEntriesBySeqs(s.ctx, db.ListEntriesBySeqsParams{ThreadID: t.id, Seqs: []int64{seq}})
		if err != nil || len(e) == 0 {
			return
		}
		m, ok := transcript.ParseMessage(transcript.Entry{Type: e[0].Type, Payload: e[0].Payload})
		if ok && m.Role == "toolResult" {
			done[m.ToolCallID] = true
			continue
		}
		for _, c := range m.ToolCalls {
			if done[c.ID] || t.live.tools[c.ID] != nil {
				continue
			}
			frame, _ := json.Marshal(map[string]any{"type": "tool_execution_start", "toolCallId": c.ID, "toolName": c.Name, "args": c.Args})
			eff := t.live.applyFrame(frame, decodeLiveFrame(frame))
			s.out().Frame(t.id, frame)
			if eff.askRecognized != "" {
				s.askRecognizedLocked(t, eff.askRecognized)
			}
		}
		return
	}
}

// queuedMessage 报告排队的命令里是否有消息命令。
func queuedMessage(q [][]byte) bool {
	for _, f := range q {
		if typ, _, ok := frameHeader(f); ok && messageCommands[typ] {
			return true
		}
	}
	return false
}
