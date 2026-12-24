package threads

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/Lynricsy/Oryn/internal/omprpc"
)

// 消息写给 agent 的方式按当时的状态定（laneLocked）：正等主人作答时不能插话，插话会撤掉提问。agent 流刚接上时这些状态还不全：
// 断开期间发生的事、控制面重启后由 orbd 重放的提问，都在流上还没读到。所以每次接上流、每次声明丢帧之后，消息先留在队里，
// 在同一条流上查询一次状态；那些帧都排在它的应答前面，收到应答就能写了。停止与只读查询不等。

// defaultCatchUpLimit 是 agent 就绪后最多等应答多久。正常只差一个来回；等不到（或查询失败）时照样写出，只是没写明方式的
// 一律排在当前回合后面：先后可能不如插话，但不会撤掉提问，也不会一直不送。
const defaultCatchUpLimit = 5 * time.Second

// beginCatchUpLocked 开始扣住消息，此前的查询与时限作废。调用方持有 t.mu。
func (t *thread) beginCatchUpLocked() {
	t.catchingUp, t.unsure = true, false
	t.catchUp++
}

// heldForCatchUp 报告这时发来的命令要不要排队：消息要等；前面有排着的时，别的命令也不能越过它们。调用方持有 t.mu。
func (t *thread) heldForCatchUp(cmdType string) bool {
	return messageCommands[cmdType] || t.queueNeedsWake() && !passiveCommand(cmdType) && !abortCommands[cmdType]
}

// catchingUpLocked 报告是否还要等；agent 就绪后从这里开始计时。调用方持有 t.mu 且 agent 就绪。
func (s *Service) catchingUpLocked(t *thread) bool {
	if t.catchingUp && t.catchUpTimed != t.catchUp {
		t.catchUpTimed = t.catchUp
		s.releaseLater(t, t.catchUp, s.catchUpLimit)
	}
	return t.catchingUp
}

// releaseLater 在 d 之后不再等第 round 次的应答。
func (s *Service) releaseLater(t *thread, round uint64, d time.Duration) {
	s.go_(func(ctx context.Context) {
		if sleepSwap(ctx, d) == nil {
			s.expireCatchUp(t, round)
		}
	})
}

// expireCatchUp 放弃第 round 次的应答；已经放行，或换了流、又丢过帧（开始了新的一次）时不动。
func (s *Service) expireCatchUp(t *thread, round uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.catchUp == round && t.catchingUp {
		slog.Warn("threads: 接上 agent 后没等到状态，消息排在当前回合后面送出", "thread", t.id)
		s.releaseLocked(t, false)
	}
}

// checkCaughtUpLocked 在流 ac 上发出查询。应答只用来确认前面的帧都读完了，内容不用：重新同步由放行后的 refreshStateLocked 做，
// 它反映的是消息与崩溃续跑写出之后的状态。调用方持有 t.mu。
func (s *Service) checkCaughtUpLocked(t *thread, ac *agentConn) {
	if t.agent != ac {
		return
	}
	t.beginCatchUpLocked()
	round, id := t.catchUp, s.newCmdID()
	frame, _ := omprpc.SetID([]byte(`{"type":"get_state"}`), id)
	fail := func(t *thread) { s.releaseLater(t, round, 0) }
	t.pending[id] = &pendingCmd{id: id, cmdType: "get_state", onDrop: fail, onSendFailure: func(t *thread, _ string) { fail(t) },
		after: func(t *thread, env omprpc.Envelope, _ json.RawMessage) {
			switch {
			case t.catchUp != round:
			case !env.OK():
				fail(t)
			case t.catchingUp:
				s.releaseLocked(t, true)
			default: // 已经不等了：写出去的不动，之后来的照常定方式
				t.unsure = false
			}
		}}
	s.dispatchLocked(t, frame)
	if t.agentReady() {
		s.catchingUpLocked(t)
	}
}

// releaseLocked 放行扣住的消息；sure 为假表示没有确认重放的帧都读完了。调用方持有 t.mu。
func (s *Service) releaseLocked(t *thread, sure bool) {
	t.catchingUp, t.unsure = false, !sure
	if orbSuspended(s.orbState(t.orbID)) {
		s.recompute(s.ctx, t) // 流已随环境冻住：留在队里，解冻的事件会下发
		return
	}
	s.onReadyLocked(s.ctx, t)
	if t.unsynced && !t.stateRefreshPendingLocked() {
		s.refreshStateLocked(t) // 撤回、fork 途中或 orb 正在冻结时 onReadyLocked 走不到刷新
	}
	s.recompute(s.ctx, t)
}
