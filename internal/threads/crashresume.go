package threads

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 回合中途崩溃（issue #9）：orbd 报 exited{restartsLeft, interrupted} 时，它已在会话里给悬挂的工具调用补了出错结果、
// 写了崩溃提示（oryn-agent-crash）。控制面在这里决定接下来怎么办：
//   - 自动续跑（设置开启、工作线程、还会重启、这段活动里还没续跑过）：被打断回合的标签先不结算，等重启的 agent 就绪后
//     投递一条 Oryn 自动消息让它接着跑，标签随续跑的回合结算；重启间隙线程仍算 working。
//   - 否则：带标签的投递以 error / agent_crashed 结算，线程进入 error（Thread.error 的 agent_crashed），
//     转录里的崩溃提示给主人手动继续的入口。下一个 agent_start 清除。

// crashErrorReason 是被崩溃打断的回合的 TurnEvent.Error。
const crashErrorReason = "agent_crashed"

// crashResumeStderrMax 是续跑提示里附带的 stderr 尾部上限（字节）。
const crashResumeStderrMax = 1 << 10

// crashResume 是排定的一次自动续跑：崩溃时的退出码与 stderr 尾、被打断回合的投递标签。
type crashResume struct {
	exitCode int
	stderr   string
	tags     []string
}

// crashResumeMessage 是自动续跑投递给 agent 的消息；首行是 Oryn 自动消息的固定格式（前端据此渲染成事件卡）。
func crashResumeMessage(exitCode int, stderr string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Oryn auto-resume · automatic] The agent process crashed (exit code %d) and was restarted; resuming the interrupted turn.\n\n", exitCode)
	b.WriteString("The previous turn was cut short when the agent process exited unexpectedly. Tool calls that were still running " +
		"lost their results and may have partially executed (see the crash notice above). Before continuing, check the actual state " +
		"the interrupted step left behind (background jobs, leftover processes, half-written files), then carry on with the task " +
		"from where it stopped. If the crash looks environmental (for example the process or memory limit was exhausted), deal with " +
		"that first instead of repeating the same step.")
	if tail := strings.TrimSpace(stderr); tail != "" {
		if len(tail) > crashResumeStderrMax {
			tail = tail[len(tail)-crashResumeStderrMax:]
		}
		b.WriteString("\n\nLast stderr lines of the crashed process:\n```\n" + tail + "\n```")
	}
	return b.String()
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
			tags = append(tags, p.tag)
			p.tag = ""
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
	if autoResume && left && t.kind == KindWork && !t.crashResumed {
		return crashErrorReason, &crashResume{exitCode: exitCode, stderr: stderr, tags: takeTurnTagsLocked(t)}
	}
	s.settleCrashTagsLocked(t, takeTurnTagsLocked(t))
	s.markCrashedLocked(t, exitCode, stderr)
	return crashErrorReason, nil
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
		"type": "prompt", "id": id, "message": crashResumeMessage(r.exitCode, r.stderr), "streamingBehavior": "followUp",
	})
	p := &pendingCmd{cmdType: "prompt", id: id, origin: originAuto}
	if len(r.tags) > 0 {
		// 第一个标签随续跑的 prompt 结算（prompt_result）；其余的在回合终结的 agent_end 结算（同 steer）
		p.tag = r.tags[0]
		t.steers = append(t.steers, r.tags[1:]...)
	}
	t.crashResumed = true
	if err := s.enqueueLocked(t, frame, p); err != nil {
		s.failTagged(t.id, p, crashErrorReason)
		s.markCrashedLocked(t, r.exitCode, r.stderr)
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
