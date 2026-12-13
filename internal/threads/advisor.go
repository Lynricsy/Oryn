package threads

// advisor 防抖：omp 的 advisor（审查主 agent 每一轮的第二个模型）常在主 agent 给出最终答复之后才提出意见，concern 及以上
// 会把主 agent 重新唤醒（omp `advisor.continueSeverity`）。完成通知若只按回合结束去抖，主人会先收到一条随即被纠正的答复。
// 这里按轮次跟踪 advisor 是否都已表态，供通知服务把完成通知推迟到那之后：
//   - 每轮 agent_start 时轮次加一；
//   - 终结的 agent_end 时，若本进程配置了 advisor（或还不知道），记为「等待表态」（StateEvent.AdvisorWait），
//     并异步发 get_advisor_status；已知没有配置时不查询，不给每个回合多加一次往返；
//   - 每次 advisor_yielded（每个 advisor 空闲时各发一次、同名无参）都异步重查；advisor 的任何事件都说明配置了 advisor；
//   - 应答只在轮次未变时采信：configured 且有 running && !yielded 的成员时继续等，否则（含查询失败、旧版 omp
//     不认识该命令）结束等待并通知 AdvisorObserver.AdvisorsSettled。
// yielded 是逐个成员的状态，所以不能收到一次 advisor_yielded 就当作全部表态。agent 退出、流断开时未决查询以合成失败结束、
// 不回调 after，等待由通知侧的上限兜底。agent 进程就绪（含重启）时忘掉「是否配置」，下一轮结束时重新查询。

import (
	"encoding/json"

	"github.com/Lynricsy/Oryn/internal/omprpc"
)

// advisorTrack 是一条线程的 advisor 表态跟踪。字段由 t.mu 保护。
type advisorTrack struct {
	// turn 在每次 agent_start 时递增；应答据此丢弃上一轮的结果。
	turn uint64
	// known / configured：本 agent 进程是否配置了 advisor（known 为假表示还不知道）。
	known, configured bool
	// waiting 为真表示本轮已结束、仍可能有 advisor 没表态。
	waiting bool
}

// advisorStatus 是 get_advisor_status 应答中本包关心的字段。
type advisorStatus struct {
	Configured bool `json:"configured"`
	Advisors   []struct {
		Status  string `json:"status"`
		Yielded bool   `json:"yielded"`
	} `json:"advisors"`
}

// pending 报告是否还有 advisor 可能对本轮提出意见：configured 且有 running 且未表态的成员。
func (a advisorStatus) pending() bool {
	if !a.Configured {
		return false
	}
	for _, m := range a.Advisors {
		if m.Status == "running" && !m.Yielded {
			return true
		}
	}
	return false
}

// advisorReadyLocked 在 agent 就绪时忘掉「是否配置」（进程可能已重启、设置可能已变）。调用方持有 t.mu。
func (t *thread) advisorReadyLocked() {
	t.advisor.known, t.advisor.configured = false, false
}

// advisorTurnStartLocked 在 agent_start 时开始新一轮。调用方持有 t.mu。
func (t *thread) advisorTurnStartLocked() {
	t.advisor.turn++
	t.advisor.waiting = false
}

// advisorTurnEndLocked 在 agent_end 时调用：终结的（isTerminal 缺省或为真）且配置了 advisor（或还不知道）时进入等待并查询。
// 调用方持有 t.mu。
func (s *Service) advisorTurnEndLocked(t *thread, line []byte) {
	var h struct {
		IsTerminal *bool `json:"isTerminal"`
	}
	if json.Unmarshal(line, &h) != nil || h.IsTerminal != nil && !*h.IsTerminal {
		return
	}
	if t.advisor.known && !t.advisor.configured {
		return
	}
	t.advisor.waiting = true
	s.queryAdvisorsLocked(t)
}

// advisorEventLocked 处理 advisor 的事件帧：说明配置了 advisor；advisor_yielded 时若在等待则重查（只是某一个成员空闲了）。
// 调用方持有 t.mu。
func (s *Service) advisorEventLocked(t *thread, typ string) {
	t.advisor.known, t.advisor.configured = true, true
	if typ == "advisor_yielded" && t.advisor.waiting {
		s.queryAdvisorsLocked(t)
	}
}

// queryAdvisorsLocked 发内部 get_advisor_status。调用方持有 t.mu。
func (s *Service) queryAdvisorsLocked(t *thread) {
	if !t.agentReady() {
		s.settleAdvisorsLocked(t)
		return
	}
	turn := t.advisor.turn
	frame := []byte(`{"type":"get_advisor_status"}`)
	err := s.enqueueLocked(t, frame, &pendingCmd{cmdType: "get_advisor_status", after: func(t *thread, env omprpc.Envelope, data json.RawMessage) {
		if t.advisor.turn != turn {
			return
		}
		var st advisorStatus
		ok := env.OK() && json.Unmarshal(data, &st) == nil
		t.advisor.known, t.advisor.configured = true, ok && st.Configured
		if !ok || !st.pending() {
			s.settleAdvisorsLocked(t)
		}
	}})
	if err != nil {
		s.settleAdvisorsLocked(t)
	}
}

// settleAdvisorsLocked 结束本轮的等待并通知观察方。调用方持有 t.mu。
func (s *Service) settleAdvisorsLocked(t *thread) {
	if !t.advisor.waiting {
		return
	}
	t.advisor.waiting = false
	notifyAdvisorsSettled(s.observer(), t.id)
}
