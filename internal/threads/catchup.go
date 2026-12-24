package threads

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/omprpc"
)

// 消息写给 agent 的方式按当时的状态定（laneLocked）：正等主人作答时不能插话，插话会撤掉提问。agent 流刚接上时这些状态还不全：
// 断开期间发生的事、控制面重启后由 orbd 重放的提问，都在流上还没读到。所以每次接上流、每次声明丢帧之后，消息先留在队里，
// 在同一条流上查询一次状态；那些帧都排在它的应答前面，收到应答就能写了。停止与只读查询不等。

// catchUpRetry 是查询没被应答（写不进流、合成的失败）时再问一次的间隔。
const catchUpRetry = time.Second

// beginCatchUpLocked 开始扣住消息，此前发出的查询作废。调用方持有 t.mu。
func (t *thread) beginCatchUpLocked() {
	t.catchingUp = true
	t.catchUp++
}

// heldForCatchUp 报告这时发来的命令要不要排队：消息要等；前面有排着的时，别的命令也不能越过它们。调用方持有 t.mu。
func (t *thread) heldForCatchUp(cmdType string) bool {
	return messageCommands[cmdType] || t.queueNeedsWake() && !passiveCommand(cmdType) && !abortCommands[cmdType]
}

// checkCaughtUpLocked 在流 ac 上发出查询，应答后放行。流断了不必再问：接上下一条时重新开始；进程退出也会换流。
// 调用方持有 t.mu。
func (s *Service) checkCaughtUpLocked(t *thread, ac *agentConn) {
	if t.agent != ac || ac.closed() || t.agentStatus == apigen.AgentStatusExited {
		return
	}
	t.beginCatchUpLocked()
	round, id := t.catchUp, s.newCmdID()
	frame, err := omprpc.SetID([]byte(`{"type":"get_state"}`), id)
	if err != nil {
		return
	}
	again := func(t *thread) {
		s.go_(func(ctx context.Context) {
			if sleepSwap(ctx, catchUpRetry) != nil {
				return
			}
			t.mu.Lock()
			defer t.mu.Unlock()
			if t.catchUp == round {
				s.checkCaughtUpLocked(t, ac)
			}
		})
	}
	p := s.stateQueryLocked(t)
	sync := p.after
	p.id, p.onDrop, p.onSendFailure = id, again, func(t *thread, _ string) { again(t) }
	p.after = func(t *thread, env omprpc.Envelope, data json.RawMessage) {
		if t.catchUp != round {
			return
		}
		if !env.OK() {
			again(t)
			return
		}
		sync(t, env, data)
		t.catchingUp = false
		s.onReadyLocked(s.ctx, t)
		s.recompute(s.ctx, t)
	}
	t.pending[id] = p
	s.dispatchLocked(t, frame)
}
