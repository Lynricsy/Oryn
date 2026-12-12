package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M53 S5：推送状态按 (线程, 项目) 各一行：主项目那行是 Thread.workState，关联项目的行进对应 LinkedRepo.workState；
// 没有采样的关联仓库没有 workState；单条读取与列表一致。
func TestLinkedReposWorkState(t *testing.T) {
	lf := newLinkedFixture(t)
	th, err := lf.s.Create(lf.ctx, CreateParams{Prompt: "x", ProjectID: lf.main, LinkedNames: &[]string{"core", "docs"}})
	require.NoError(t, err)
	for project, state := range map[string]string{lf.main: "pushed", lf.core: "unpushed"} {
		require.NoError(t, lf.st.Q.UpsertThreadWorkSample(lf.ctx, db.UpsertThreadWorkSampleParams{
			ThreadID: th.ID, ProjectID: project, Uncommitted: 1, Commits: "[]", SampledAt: 5,
		}))
		_, err := lf.st.Q.SetThreadWorkVerdict(lf.ctx, db.SetThreadWorkVerdictParams{State: state, ThreadID: th.ID, ProjectID: project, SampledAt: 5})
		require.NoError(t, err)
	}

	got, err := lf.s.Get(lf.ctx, th.ID)
	require.NoError(t, err)
	list, err := lf.s.List(lf.ctx, ListFilter{})
	require.NoError(t, err)
	require.Len(t, list, 1)
	for name, v := range map[string]apigen.Thread{"Get": got, "List": list[0]} {
		require.NotNil(t, v.WorkState, name)
		assert.EqualValues(t, "pushed", v.WorkState.State, name)
		require.Len(t, v.LinkedRepos, 2, name)
		require.NotNil(t, v.LinkedRepos[0].WorkState, name)
		assert.EqualValues(t, "unpushed", v.LinkedRepos[0].WorkState.State, name)
		assert.Nil(t, v.LinkedRepos[1].WorkState, name)
	}
}
