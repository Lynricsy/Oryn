package threads

import (
	"context"
	"log/slog"
)

// agentAutoResume 返回线程在 agent 崩溃后是否自动续跑被打断的一轮（issue #9）：所属项目设了覆盖用覆盖，
// 否则用全局开关（owner.agent_auto_resume，缺省开启）。任何读取错误（含线程不存在）按开启处理。
func (s *Service) agentAutoResume(ctx context.Context, threadID string) bool {
	v, err := s.st.Q.GetThreadAgentAutoResume(ctx, threadID)
	if err != nil {
		slog.Warn("threads: 读取崩溃后自动续跑设置失败，按开启处理", "thread", threadID, "err", err)
		return true
	}
	return v != 0
}
