package research

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// jobsByID 调 Jobs 并按 id 取出四条。
func (f *fixture) jobsByID() map[string]apigen.SystemJob {
	f.t.Helper()
	jobs, err := f.s.Jobs(f.ctx)
	require.NoError(f.t, err)
	ids := make([]string, len(jobs))
	out := map[string]apigen.SystemJob{}
	for i, j := range jobs {
		ids[i] = j.ID
		out[j.ID] = j
	}
	require.Equal(f.t, []string{"research.web", "research.mine", "research.internal", "research.mcp"}, ids)
	return out
}

func TestJobs(t *testing.T) {
	f := newFixture(t)
	for id, j := range f.jobsByID() {
		assert.False(t, j.Enabled, "总开关关着：%s", id)
		assert.Nil(t, j.NextRunAt, "未启用不给下次：%s", id)
		assert.Nil(t, j.LastRunAt, "没跑过：%s", id)
	}

	f.enable()
	jobs := f.jobsByID()
	assert.True(t, jobs["research.web"].Enabled)
	assert.True(t, jobs["research.mine"].Enabled, "打开总开关时定下挖掘起点")
	assert.True(t, jobs["research.internal"].Enabled)
	assert.True(t, jobs["research.mcp"].Enabled, "没有 MCP 工具时，对话跟进默认开着也算启用")
	assert.Equal(t, 300, *jobs["research.mine"].EverySeconds)
	assert.Nil(t, jobs["research.web"].EverySeconds)

	// 对话跟进关掉且没有 MCP 工具：MCP 检查不会运行。
	_, err := f.st.DB.ExecContext(f.ctx, `INSERT INTO proactive_settings (id, normal_daily, urgent_daily, followup_daily, preferences, updated_at)
		VALUES (1, 4, 3, 0, '', 1)`)
	require.NoError(t, err)
	assert.False(t, f.jobsByID()["research.mcp"].Enabled)
	f.enable(func(in *apigen.ResearchSettings) {
		in.Mcp = true
		in.McpTools = map[string][]string{"gmail": {"search"}}
	})
	assert.True(t, f.jobsByID()["research.mcp"].Enabled, "开了 MCP 且有工具")
	f.webOn = false
	assert.False(t, f.jobsByID()["research.web"].Enabled, "全局助手联网关着")
	f.webOn = true

	// 一次超时失败的公网运行。
	tp := f.topic("t", "q")
	f.due(tp.ID)
	f.s.step(f.ctx)
	var d delivery
	f.host.mu.Lock()
	for _, x := range f.host.delivered {
		if x.role == RoleWeb {
			d = x
		}
	}
	f.host.mu.Unlock()
	require.NotEmpty(t, d.runID)
	f.clk.Add(runTimeout + time.Minute)
	f.s.step(f.ctx)

	before, err := f.st.Q.GetResearchSettings(f.ctx)
	require.NoError(t, err)
	web := f.jobsByID()["research.web"]
	after, err := f.st.Q.GetResearchSettings(f.ctx)
	require.NoError(t, err)
	assert.Equal(t, before, after, "Jobs 不改设置行（游标不动）")

	require.NotNil(t, web.LastStatus)
	assert.Equal(t, apigen.SystemJobLastFailed, *web.LastStatus)
	require.NotNil(t, web.LastDetail)
	assert.Equal(t, "timeout", *web.LastDetail)
	run, err := f.st.Q.GetResearchRun(f.ctx, d.runID)
	require.NoError(t, err)
	assert.Equal(t, run.StartedAt, *web.LastRunAt)
	got, err := f.s.GetTopic(f.ctx, tp.ID)
	require.NoError(t, err)
	require.NotNil(t, web.NextRunAt)
	assert.Equal(t, *got.NextRunAt, *web.NextRunAt, "下次 = 最早到期的话题")
}
