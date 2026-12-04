package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestAgentAutoResumeSetting(t *testing.T) {
	f := newFixture(t, Config{})
	assert.True(t, f.s.agentAutoResume(f.ctx, "T-missing"), "线程不存在：按开启")

	orb := f.orb("ready")
	bare := f.thread(orb, "idle")
	assert.True(t, f.s.agentAutoResume(f.ctx, bare.id), "尚无所有者：缺省开启")

	require.NoError(t, f.st.Q.CreateOwner(f.ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	on, off := true, false
	for _, tc := range []struct {
		name    string
		global  bool
		project *bool
		want    bool
	}{
		{"全局开·继承", true, nil, true},
		{"全局开·项目开", true, &on, true},
		{"全局开·项目关", true, &off, false},
		{"全局关·继承", false, nil, false},
		{"全局关·项目开", false, &on, true},
		{"全局关·项目关", false, &off, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var g int64
			if tc.global {
				g = 1
			}
			_, err := f.st.Q.SetOwnerAgentAutoResume(f.ctx, g)
			require.NoError(t, err)
			prj := ids.New("prj")
			require.NoError(t, f.st.Q.CreateProject(f.ctx, db.CreateProjectParams{ID: prj, Name: prj, CreatedAt: 1, UpdatedAt: 1, AgentAutoResume: tc.project}))
			id := ids.Thread()
			require.NoError(t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: "work", ID: id, ProjectID: &prj, OrbID: &orb,
				TitleSource: "auto", State: "idle", SessionDir: sessionDirOf(id), CreatedAt: 1, UpdatedAt: 1}))
			assert.Equal(t, tc.want, f.s.agentAutoResume(f.ctx, id))
			assert.Equal(t, tc.global, f.s.agentAutoResume(f.ctx, bare.id), "无项目的线程跟随全局")
		})
	}
}
