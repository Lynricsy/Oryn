package threads

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 控制面发起的待答请求的 id 前缀：确认卡（M19，coord 用 ids.New("cfm") 生成；M42 守门人卡同前缀）与全局助手视图的阻塞作答
// （M33，ids.New("vwa")）。确认卡不阻塞 agent（见 Live.Status），视图的阻塞作答是 agent 的工具调用在等它。
const (
	hostUIPrefix   = "cfm_"
	hostViewPrefix = "vwa_"
	// ReviewUIPrefix 是「做完换人查」等主人定的提问卡（crosscheck）：同确认卡，不阻塞 agent；应答交给 SetReviewAnswered。
	ReviewUIPrefix = "rvw_"
)

// isHostCard 报告待答请求 id 是否是控制面的卡（确认卡、审查提问）：由 RequestUI 挂上（在 host 里）且以 cfm_ / rvw_ 开头。
func isHostCard(host map[string]json.RawMessage, id string) bool {
	_, ok := host[id]
	return ok && (strings.HasPrefix(id, hostUIPrefix) || strings.HasPrefix(id, ReviewUIPrefix))
}

// RequestUI 在线程里挂一个控制面发起的待答请求：只接受 id 以 cfm_ 开头的 confirm / select 类（M19 确认卡、M42 守门人卡）
// 、id 以 vwa_ 开头的 input 类（M33 视图的阻塞作答）与 id 以 rvw_ 开头的 ask 类 extension_ui_request 帧。请求像 agent 的请求一样进实时缓冲、广播给
// 客户端、触发 InputRequested 并让线程变为 awaiting_input（确认卡在回合进行中不打断 working，回合结束后才是 awaiting_input，
// 见 Live.Status）；主人的应答不写 agent 流，而在后台交给 Coordinator.UIAnswered。
// 同一 id 重复调用幂等。
func (s *Service) RequestUI(ctx context.Context, threadID string, frame json.RawMessage) error {
	var h frameHead
	if json.Unmarshal(frame, &h) != nil || h.Type != "extension_ui_request" ||
		!(((h.Method == "confirm" || h.Method == "select") && strings.HasPrefix(h.ID, hostUIPrefix)) ||
			(h.Method == "input" && strings.HasPrefix(h.ID, hostViewPrefix)) ||
			(h.Method == "ask" && strings.HasPrefix(h.ID, ReviewUIPrefix))) {
		return errf("invalid_frame", "host ui request must be a confirm or select extension_ui_request with a "+hostUIPrefix+" id or an input one with a "+hostViewPrefix+" id")
	}
	t, err := s.get(ctx, threadID)
	if err != nil {
		return err
	}
	frame = append(json.RawMessage(nil), frame...)
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.hostUI[h.ID]; ok {
		return nil
	}
	if t.hostUI == nil {
		t.hostUI = map[string]json.RawMessage{}
	}
	t.hostUI[h.ID] = frame
	t.live.ApplyFrame(frame)
	s.out().Frame(t.id, frame)
	s.observer().InputRequested(InputEvent{ThreadID: t.id, RequestID: h.ID, Frame: frame})
	s.recompute(ctx, t)
	return nil
}

// SetReviewAnswered 设置审查提问的应答去处；须在服务对外可用之前调用。
func (s *Service) SetReviewAnswered(f func(ctx context.Context, threadID string, resp json.RawMessage)) {
	s.reviewAnswered = f
}

// WithdrawUI 撤回一个控制面发起的待答请求（过期、超时、调用取消）：从实时缓冲移除并广播 ui.resolved、InputResolved。
// 返回是否撤回了；不存在（已作答或已撤回）时什么都不做、返回 false。
func (s *Service) WithdrawUI(ctx context.Context, threadID, id string) bool {
	return s.WithdrawUIWithReason(ctx, threadID, id, "")
}

// WithdrawUIWithReason 撤回请求，并把已知原因传给关心它的通知接收方。
func (s *Service) WithdrawUIWithReason(ctx context.Context, threadID, id string, reason apigen.WsServerNotificationsResolvedReason) bool {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.hostUI[id]; !ok {
		return false
	}
	delete(t.hostUI, id)
	t.answered.end(id) // 之后到的作答明确没有收下
	t.live.ResolveUI(id)
	s.out().UIResolved(t.id, id)
	s.obs.Load().inputResolved(t.id, id, reason)
	s.recompute(ctx, t)
	return true
}

// answerHostUILocked 处理主人对 hostUI 请求的应答：与 agent 请求同样解决与广播，但不写 agent 流、不唤醒 orb；
// 应答在后台交给 Coordinator.UIAnswered。调用方持有 t.mu（返回后仍持有）。
func (s *Service) answerHostUILocked(ctx context.Context, t *thread, id string, frame json.RawMessage) {
	delete(t.hostUI, id)
	t.live.ResolveUI(id)
	s.out().UIResolved(t.id, id)
	s.obs.Load().inputResolved(t.id, id, apigen.ResolutionAnswered)
	s.clearUnreadLocked(ctx, t)
	s.recompute(ctx, t)
	s.observer().Seen(t.id)
	if strings.HasPrefix(id, ReviewUIPrefix) {
		if answered := s.reviewAnswered; answered != nil {
			threadID, resp := t.id, append(json.RawMessage(nil), frame...)
			s.go_(func(ctx context.Context) { answered(ctx, threadID, resp) })
		}
		return
	}
	if c := s.coord; c != nil {
		threadID, resp := t.id, append(json.RawMessage(nil), frame...)
		s.go_(func(ctx context.Context) { c.UIAnswered(ctx, threadID, id, resp) })
	}
}

// approvesLate 报告 answer 是不是在批准截止之后批准一张确认卡（卡面的 deadline，UTC 毫秒）。
func approvesLate(req, answer json.RawMessage, now int64) bool {
	var r struct {
		Oryn struct {
			Card struct {
				Deadline int64 `json:"deadline"`
			} `json:"card"`
		} `json:"oryn"`
	}
	var a struct {
		Confirmed bool `json:"confirmed"`
	}
	if json.Unmarshal(req, &r) != nil || json.Unmarshal(answer, &a) != nil {
		return false
	}
	d := r.Oryn.Card.Deadline
	return a.Confirmed && d != 0 && now >= d
}
