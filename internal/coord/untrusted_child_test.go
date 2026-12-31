package coord

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// agentOnly 是线程服务的 GitHub 桩：记下 untrusted，一律给 Agent 槽位。
type agentOnly struct{ untrusted []bool }

func (a *agentOnly) ResolveAutomationSlot(_ context.Context, untrusted bool) (string, string, error) {
	a.untrusted = append(a.untrusted, untrusted)
	return "agent", "", nil
}

// ownerDefaultProfile 按 ResolveForNewOrb 的语义解析：explicit == nil → 项目默认 Profile。
type ownerDefaultProfile struct{ explicit []*string }

func (p *ownerDefaultProfile) ResolveForNewOrb(_ context.Context, explicit *string, _ string, _ apigen.BrowserProfileMode) (string, error) {
	p.explicit = append(p.explicit, explicit)
	if explicit == nil {
		return "bpf_default", nil
	}
	return *explicit, nil
}

// M38 S6 反向权限第 7 项：访问令牌（或 webhook）建的不可信线程里，orb 内 agent 经 ctl thread.create 建的子线程同样不可信——
// 不走项目默认 Profile、新 orb 全自动且不可信、GitHub 身份按不可信解析为 Agent 槽位。
func TestOrbThreadCreateFromUntrustedParent(t *testing.T) {
	e := newEnv(t, true)
	gh := &agentOnly{}
	prof := &ownerDefaultProfile{}
	e.th.SetGitHub(gh)
	e.th.SetProfiles(prof)
	prj := e.project("alpha")
	parent, err := e.th.Create(e.ctx, threads.CreateParams{Prompt: "[Oryn API message via access token tok_x]\nx", ProjectID: prj, Automation: true, Untrusted: true})
	require.NoError(t, err)
	require.NotNil(t, parent.OrbID)

	res, err := e.c.onThreadCreate(e.ctx, *parent.OrbID, raw(apigen.LinkCtlThreadCreateParams{ThreadID: parent.ID, Prompt: "sub task"}))
	require.NoError(t, err)
	child := e.row(res.(apigen.LinkCtlThreadInfo).ID)
	assert.Equal(t, parent.ID, deref(child.ParentThreadID))
	assert.True(t, child.Untrusted, "子线程继承不可信标记")
	require.Len(t, prof.explicit, 2)
	require.NotNil(t, prof.explicit[1], "子线程不走项目默认 Profile")
	assert.Empty(t, *prof.explicit[1])
	assert.Equal(t, []bool{true, true}, gh.untrusted, "子线程的 GitHub 身份按不可信解析")
	require.NotNil(t, child.OrbID)
	orb, err := e.st.Q.GetOrb(e.ctx, *child.OrbID)
	require.NoError(t, err)
	assert.NotEqual(t, *parent.OrbID, orb.ID, "子线程在新 orb 上")
	assert.True(t, orb.Automation)
	assert.True(t, orb.Untrusted)
	assert.Equal(t, "agent", orb.GithubIdentity)
}

// 不可信线程只能给自己这条线程设定时，不能借定时开出新线程；设完仍不可信。
func TestUntrustedThreadSchedulesOnlyItself(t *testing.T) {
	e := newEnv(t, true)
	e.th.SetGitHub(&agentOnly{})
	e.th.SetProfiles(&ownerDefaultProfile{})
	me, err := e.th.Create(e.ctx, threads.CreateParams{Prompt: "x", ProjectID: e.project("alpha"), Automation: true, Untrusted: true})
	require.NoError(t, err)
	require.NotNil(t, me.OrbID)
	other := e.threadOn(e.newOrb(), "", "", "")
	every := "1h"
	put := func(in apigen.ScheduleInput) (any, error) {
		in.Kind, in.Every, in.Prompt = "every", &every, "p"
		return e.c.onSchedulePut(e.ctx, *me.OrbID, raw(apigen.LinkCtlSchedulePutParams{ThreadID: me.ID, Input: in}))
	}
	_, err = put(apigen.ScheduleInput{ThreadID: &other.ID})
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
	mode := apigen.ScheduleModeNewThread
	_, err = put(apigen.ScheduleInput{Mode: &mode})
	assert.Equal(t, CodeInvalidSchedule, ctlCode(t, err))
	res, err := put(apigen.ScheduleInput{})
	require.NoError(t, err)
	assert.Equal(t, me.ID, deref(res.(apigen.LinkCtlScheduleResult).Schedule.ThreadID))
	assert.True(t, e.row(me.ID).Untrusted)
}
