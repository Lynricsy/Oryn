package threads

import (
	"context"
	"log/slog"
	"maps"
	"time"

	"github.com/Lynricsy/Oryn/internal/omprpc"
)

// 运行 / 静止只由 agent 的帧推进（agent_start、agent_end、session_settled），漏掉或误判一次，之后就没有帧来纠正：回合还在跑却显示空闲，
// 或早已静止却一直显示运行中。这里定期找出对不上的线程，问一次 Core，以它的回答为准。get_state 的应答很大（整份系统提示与工具表），
// 所以只问有疑点的，静止的线程一律不问。

const (
	// stateCheckInterval 是找疑点的间隔。
	stateCheckInterval = 15 * time.Second
	// stateCheckQuiet 是显示运行中而一帧也没有多久之后要问一次：长工具可能一直没有输出，也可能早就结束了。
	stateCheckQuiet = 2 * time.Minute
)

// stateCheck 是核对一条线程用的记录。marks 在每次回合起止、每次写出会开始回合的命令时加一：两次看到同一个值，说明其间没有换过回合。
type stateCheck struct {
	marks int64
	// stray 为真表示没有回合在跑时收到了只有回合里才有的帧。
	stray bool
	// seen 是上次看到疑点时的 marks，asked 是问过、Core 也说没有不一致时的 marks；都加了一，0 = 没有。
	seen, asked int64
	// at 是上次问的时间（毫秒）。
	at int64
}

func (s *Service) stateCheckLoop(ctx context.Context) {
	tick := time.NewTicker(stateCheckInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			s.checkStates()
		}
	}
}

// checkStates 核对一遍已加载的线程。
func (s *Service) checkStates() {
	for _, t := range s.loadedThreads() {
		t.mu.Lock()
		s.checkStateLocked(t)
		t.mu.Unlock()
	}
}

// checkStateLocked 连着两次看到同一个疑点才问：回合刚结束时，Core 要过一会儿才报静止，其间也可能还答「在跑」。调用方持有 t.mu。
func (s *Service) checkStateLocked(t *thread) {
	c := &t.check
	if !s.doubtfulLocked(t) || !s.canDispatchLocked(t) || t.stateRefreshPendingLocked() {
		c.seen = 0
		return
	}
	if at := c.marks + 1; c.seen != at {
		c.seen = at
		return
	}
	c.seen, c.at = 0, s.now()
	s.queryStateLocked(t, true)
}

// dropStateQueries 作废已写出、还没应答的内部状态查询。
func (s *Service) dropStateQueries(t *thread) {
	t.mu.Lock()
	defer t.mu.Unlock()
	maps.DeleteFunc(t.pending, func(_ string, p *pendingCmd) bool { return p.refreshesState && p.sent })
}

// doubtfulLocked 报告线程的运行 / 静止标志是否可疑。调用方持有 t.mu。
func (s *Service) doubtfulLocked(t *thread) bool {
	switch {
	case t.unsynced:
		return true // 重新同步的查询没有得到答复
	case t.live.working:
		return s.now()-max(t.lastFrameAt.Load(), t.check.at) >= stateCheckQuiet.Milliseconds()
	case t.live.pendingAsync:
		return false
	}
	return (!t.settled || t.check.stray) && t.check.asked != t.check.marks+1
}

// noteFrame 记下 agent 的一帧，在 Live 处理之前调用。
func (c *stateCheck) noteFrame(typ string, working bool) {
	switch typ {
	case "agent_start", "agent_end", "session_settled":
		c.marks++
		c.stray = false
	case "tool_execution_start", "message_update":
		if !working && !c.stray {
			c.stray, c.asked = true, 0
		}
	}
}

// compareStateLocked 比对核对得到的快照：与控制面不一致时置 unsynced，由调用方接着按重新同步处理。调用方持有 t.mu，并已核对
// 问的期间没有换过回合。
func (s *Service) compareStateLocked(t *thread, rs RunState) {
	c := &t.check
	if t.unsynced || rs.IsStreaming == nil || rs.IsSettled == nil {
		return
	}
	running, settled := *rs.IsStreaming, *rs.IsSettled
	falseIdle, falseBusy := running && !t.live.working, !running && settled && (t.live.working || !t.settled)
	switch {
	case !falseIdle && !falseBusy:
		c.stray, c.asked = false, c.marks+1
		return
	case falseBusy && t.promptInFlightLocked():
		return // 刚写出的消息马上开始回合
	}
	slog.Warn("threads: 线程状态与 agent 不一致，按 agent 的对齐", "thread", t.id, "orb", t.orbID, "state", t.state,
		"working", t.live.working, "began", t.began, "settled", t.settled, "agentStreaming", running, "agentSettled", settled,
		"sinceLastFrame", time.Duration(s.now()-t.lastFrameAt.Load())*time.Millisecond)
	t.unsynced = true
}

// noteRefusedLocked 在回合进行中有消息没有开启回合时留一条日志：它不进会话记录，事后别处查不到。调用方持有 t.mu。
func noteRefusedLocked(t *thread, p *pendingCmd, env omprpc.Envelope, local bool) {
	if t.began && t.live.working {
		slog.Info("threads: 回合进行中，一条命令没有开启新回合", "thread", t.id, "command", p.cmdType, "id", env.ID, "local", local)
	}
}
