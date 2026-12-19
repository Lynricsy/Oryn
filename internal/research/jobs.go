package research

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/proactive"
)

// jobDetailMax 是作业总览里上次运行说明的上限（字符数）。
const jobDetailMax = 200

// Jobs 返回四条研究管线的后台作业概况（M55 系统后台作业总览）。只读：不推进任何游标，也不调用各管线的到期判定。
func (s *Service) Jobs(ctx context.Context) ([]apigen.SystemJob, error) {
	set, err := s.loadSettings(ctx)
	if err != nil {
		return nil, err
	}
	pref, err := proactive.Load(ctx, s.st.Q)
	if err != nil {
		return nil, err
	}
	on := set.Enabled == 1
	webOn := on && set.Web == 1 && (s.cfg.WebAccess == nil || s.cfg.WebAccess(ctx))
	mcpOn := on && ((set.Mcp == 1 && len(mcpTools(set)) > 0) || pref.FollowupDaily > 0)

	web := apigen.SystemJob{ID: "research.web", Kind: apigen.SystemJobResearchWeb, Enabled: webOn}
	if webOn {
		next, err := s.st.Q.EarliestResearchTopicRun(ctx)
		if err != nil {
			return nil, err
		}
		if next > 0 {
			web.NextRunAt = &next
		}
	}
	mine := apigen.SystemJob{
		ID: "research.mine", Kind: apigen.SystemJobResearchMine, Enabled: on && set.Mine == 1 && set.MineSince != nil,
		EverySeconds: new(int(mineEvery.Seconds())),
	}
	internal := apigen.SystemJob{
		ID: "research.internal", Kind: apigen.SystemJobResearchInternal, Enabled: on && set.Internal == 1,
		EverySeconds: new(int(internalEvery.Seconds())),
	}
	if internal.Enabled && set.InternalCursor != nil {
		internal.NextRunAt = new(*set.InternalCursor + internalEvery.Milliseconds())
	}
	mcp := apigen.SystemJob{
		ID: "research.mcp", Kind: apigen.SystemJobResearchMcp, Enabled: mcpOn,
		EverySeconds: new(int(mcpEvery.Seconds())),
	}
	if mcpOn && set.McpCursor != nil {
		mcp.NextRunAt = new(*set.McpCursor + mcpEvery.Milliseconds())
	}

	out := []apigen.SystemJob{web, mine, internal, mcp}
	pipelines := []string{PipelineWeb, PipelineMine, PipelineInternal, PipelineMCP}
	for i := range out {
		if err := s.lastRun(ctx, pipelines[i], &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// lastRun 把管线最近一次运行填进作业的 last* 字段；从没跑过时留空。
func (s *Service) lastRun(ctx context.Context, pipeline string, j *apigen.SystemJob) error {
	r, err := s.st.Q.LatestResearchRunByPipeline(ctx, pipeline)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	j.LastRunAt = &r.StartedAt
	var status apigen.SystemJobLastStatus
	detail := ""
	switch r.Status {
	case "running":
		status = apigen.SystemJobLastRunning
	case "failed":
		status = apigen.SystemJobLastFailed
		detail = deref(r.Error)
	default:
		status = apigen.SystemJobLastOk
		detail = r.Outcome
	}
	j.LastStatus = &status
	if detail != "" {
		j.LastDetail = new(truncRunes(detail, jobDetailMax))
	}
	return nil
}
