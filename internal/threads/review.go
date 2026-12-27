package threads

import (
	"context"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// SetCheckedBy 登记正在查 threadID 的隐藏对话，它在做什么由此显示在被查的线程上；by 为空时取消。
func (s *Service) SetCheckedBy(threadID, by string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if by == "" {
		delete(s.checkedBy, threadID)
	} else {
		s.checkedBy[threadID] = by
	}
}

// checking 返回隐藏对话 id 正在查的线程。
func (s *Service) checking(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for checked, by := range s.checkedBy { // 同时在查的只有几条
		if by == id {
			return checked
		}
	}
	return ""
}

func (s *Service) reviewAPI(r db.ThreadReview) *apigen.ThreadReview {
	out := ReviewAPI(r)
	s.mu.Lock()
	by := s.checkedBy[r.ThreadID]
	s.mu.Unlock()
	if by != "" && r.State == "checking" {
		out.Activity = s.activityPtr(by)
	}
	return &out
}

// ReviewAPI 是线程摘要里的「做完换人查」。
func ReviewAPI(r db.ThreadReview) apigen.ThreadReview {
	out := apigen.ThreadReview{
		Enabled: r.Enabled, State: apigen.ThreadReviewState(r.State), Backs: int(r.Backs), Items: int(r.Items), ChangedAt: r.ChangedAt,
		Detail: optStr(r.Detail), Role: optStr(r.Role), RoleAlias: optStr(r.RoleAlias), Model: optStr(r.Model), ThinkingLevel: optStr(r.ThinkingLevel), Focus: optStr(r.Focus),
	}
	if r.Reason != "" {
		out.Reason = new(apigen.ThreadReviewReason(r.Reason))
	}
	return out
}

// Busy 报告停着的线程是不是马上还会动：有没送出或没应答的消息，或还有后台子 agent 在跑。advising 为真表示顾问还没表态，
// 它可能把 agent 重新唤醒；等多久由调用方定。
func (s *Service) Busy(ctx context.Context, threadID string) (busy, advising bool, err error) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return false, false, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.live.working || t.queueNeedsWake() || t.deliveries > 0 || len(t.msgOrder) > 0 || len(t.live.roster) > 0, t.advisor.waiting, nil
}
