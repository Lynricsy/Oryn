package schedule

import (
	"context"
	"log/slog"
)

// ScopeChanged 在线程换 Space、Space 换项目或项目删除之后调用：暂停 Space 协调者设在已离开其范围的线程上的定时
// （paused_reason = out_of_scope），刷新线程摘要、重上定时器并推送失效通知。主人与其它 agent 设的定时不动；线程回到
// 范围内也不自动恢复。每次 Tick 之前也查一次，所以漏调时到期的定时同样不会触发。
func (s *Service) ScopeChanged(ctx context.Context) {
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	if s.pauseOutOfScope(ctx) {
		s.armLocked(ctx)
	}
}

// pauseOutOfScope 暂停范围外的协调者定时，报告有没有暂停过。调用方持 loopMu，并负责重上定时器。
func (s *Service) pauseOutOfScope(ctx context.Context) bool {
	paused, err := s.st.Q.PauseSchedulesOutOfScope(ctx, s.cfg.Now().UnixMilli())
	if err != nil {
		slog.Warn("schedule: 暂停范围外的协调者定时失败", "err", err)
		return false
	}
	for _, id := range paused {
		slog.Info("schedule: 目标线程已离开 Space 的范围，暂停协调者设的定时", "schedule", id, "reason", pausedOutOfScope)
	}
	s.publishMany(ctx, paused)
	return len(paused) > 0
}

// CoordinatorSpaceOf 返回定义线程内定时的协调者所属的 Space（"" = 不是协调者设的）。
func (s *Service) CoordinatorSpaceOf(ctx context.Context, id string) (string, error) {
	row, err := s.getRow(ctx, id)
	if err != nil {
		return "", err
	}
	return deref(row.CoordinatorSpaceID), nil
}
