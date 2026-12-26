package threads

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/omprpc"
)

// agent 状态停在 starting 时，线程的消息只排队、不写出。正常情况下 orbd 会报 ready（每条 agent 流一次）；这里不指望它一定
// 收得到：隔一段时间自己核对一次，agent 其实已经在应答就按就绪处理。

// defaultStartCheck 是核对的间隔。正常启动要几秒，进程就绪后 ready 与 agent 流在同一条 link 上先后到达，相差以毫秒计；提早
// 核对也不会误判（见 probeStartLocked），间隔只决定状态错了时消息最多多等多久。
const defaultStartCheck = 10 * time.Second

// statusLink 是一次 agent.status 的来源。
type statusLink struct {
	orb string
	gen uint64
}

// watchStartLocked 在线程停在 starting 期间定时核对。orb 不在运行时停下，它就绪或 agent 流连上时再开始。调用方持有 t.mu。
func (s *Service) watchStartLocked(t *thread) {
	if t.watchingStart || t.agentStatus != apigen.AgentStatusStarting {
		return
	}
	t.watchingStart = s.go_(func(ctx context.Context) {
		tick := time.NewTicker(s.startCheck)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			t.mu.Lock()
			t.watchingStart = t.agentStatus == apigen.AgentStatusStarting && s.orbState(t.orbID) == orbStateReady
			again := t.watchingStart
			start := again && s.checkStartLocked(t)
			t.mu.Unlock()
			if !again {
				return
			}
			if start {
				s.startAgent(ctx, t.id)
			}
		}
	})
}

// checkStartLocked 核对一次；返回 true 时应再发一次 agent.start：没有 agent 流、又有消息等着，orbd 可能没收到上一次的。
// agent.start 是幂等的，进程已在时 orbd 只重开 agent 流，不会重启它。调用方持有 t.mu。
func (s *Service) checkStartLocked(t *thread) bool {
	if t.starting || t.stopping || t.deleting || t.failed {
		return false
	}
	if t.agent == nil {
		if _, up := s.orbs.Ctl(t.orbID); !up {
			return false
		}
		return len(t.queue) > 0 || len(t.msgOrder) > 0
	}
	s.probeStartLocked(t)
	return false
}

// probeStartLocked 在 agent 流上发一次只读查询。orbd 把它留到进程完成初始化之后才交给 agent，所以慢启动只是晚一点答，进程中途
// 退出则答失败；收到成功应答就说明 agent 已经就绪。每条流只问一次。调用方持有 t.mu 且 t.agent 非空。
func (s *Service) probeStartLocked(t *thread) {
	if t.startProbe == t.agent {
		return
	}
	id := s.newCmdID()
	frame, err := omprpc.SetID([]byte(`{"type":"get_state"}`), id)
	if err != nil {
		return
	}
	t.startProbe = t.agent
	p := &pendingCmd{id: id, cmdType: "get_state"}
	p.after = func(t *thread, env omprpc.Envelope, _ json.RawMessage) {
		if !env.OK() || p.on != t.agent || t.agentStatus != apigen.AgentStatusStarting {
			return
		}
		slog.Warn("threads: agent 已在应答却停在启动中，按就绪处理", "thread", t.id, "orb", t.orbID, "queued", len(t.queue), "link", s.orbs.LinkGen(t.orbID))
		s.agentUpLocked(s.ctx, t)
		s.recompute(s.ctx, t)
	}
	t.pending[id] = p
	s.dispatchLocked(t, frame)
}

// agentUpLocked 记下 agent 已就绪，下发排队的命令。调用方持有 t.mu。
func (s *Service) agentUpLocked(ctx context.Context, t *thread) {
	s.setAgentStatusLocked(t, apigen.AgentStatusReady)
	t.procReady, t.wasBusy = true, false
	s.clearFailedLocked(t)
	t.startStopped = false
	s.onReadyLocked(ctx, t)
}
