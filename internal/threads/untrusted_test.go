package threads

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// defaultProfiles 按 ResolveForNewOrb 的语义解析：explicit == nil → 项目默认 Profile；否则原样（空串 = 不用）。
type defaultProfiles struct {
	explicit []*string
}

func (p *defaultProfiles) ResolveForNewOrb(_ context.Context, explicit *string, _ string, _ apigen.BrowserProfileMode) (string, error) {
	p.explicit = append(p.explicit, explicit)
	if explicit == nil {
		return "bpf_default", nil
	}
	return *explicit, nil
}

func threadErrCode(t *testing.T, err error) string {
	t.Helper()
	var te *Error
	require.ErrorAs(t, err, &te)
	return te.Code
}

// M38 S3：不可信线程只能全自动、新建 orb、不带 Profile；违反时回 invalid，且不建 orb。
func TestCreateUntrustedRejectsOwnerResources(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.SetGitHub(&recordingAutomation{})
	f.s.SetProfiles(&defaultProfiles{})
	pid := "bpf_A"
	orbID := f.orb("ready")
	for name, p := range map[string]CreateParams{
		"profile":       {Prompt: "x", Automation: true, Untrusted: true, BrowserProfileID: &pid},
		"orb":           {Prompt: "x", Automation: true, Untrusted: true, OrbID: orbID},
		"runner":        {Prompt: "x", Automation: true, Untrusted: true, RunnerID: "prov_x", Dir: "/w"},
		"no automation": {Prompt: "x", Untrusted: true},
	} {
		_, err := f.s.Create(f.ctx, p)
		assert.Equal(t, "invalid", threadErrCode(t, err), name)
	}
	assert.Empty(t, f.orbs.createCalls())
}

// M38 S3 / D6：不可信线程不走项目默认 Profile——ResolveForNewOrb 收到指向空串的指针；线程行 untrusted = 1。
func TestCreateUntrustedNoDefaultProfile(t *testing.T) {
	f := newFixture(t, Config{})
	gh := &recordingAutomation{}
	f.s.SetGitHub(gh)
	prof := &defaultProfiles{}
	f.s.SetProfiles(prof)

	th, err := f.s.Create(f.ctx, CreateParams{Prompt: "x", Automation: true, Untrusted: true})
	require.NoError(t, err)
	require.Len(t, prof.explicit, 1)
	require.NotNil(t, prof.explicit[0])
	assert.Empty(t, *prof.explicit[0])
	calls := f.orbs.createCalls()
	require.Len(t, calls, 1)
	assert.Empty(t, calls[0].BrowserProfileID)
	assert.True(t, calls[0].Automation)
	assert.Equal(t, "agent", calls[0].GithubIdentity)
	assert.True(t, calls[0].Untrusted, "新 orb 标为不可信（M38 S3a）")
	assert.Equal(t, []bool{true}, gh.untrusted)
	row, err := f.st.Q.GetThread(f.ctx, th.ID)
	require.NoError(t, err)
	assert.True(t, row.Untrusted)

	// 可信线程照旧走项目默认，行上 untrusted = 0
	th, err = f.s.Create(f.ctx, CreateParams{Prompt: "y"})
	require.NoError(t, err)
	require.Len(t, prof.explicit, 2)
	assert.Nil(t, prof.explicit[1])
	assert.Equal(t, "bpf_default", f.orbs.createCalls()[1].BrowserProfileID)
	assert.False(t, f.orbs.createCalls()[1].Untrusted)
	row, err = f.st.Q.GetThread(f.ctx, th.ID)
	require.NoError(t, err)
	assert.False(t, row.Untrusted)
}

// M38 S3a：有项目的不可信线程把 Untrusted 交给 ClaimPool（orbs.ClaimPool 据此不认领），没认领到再建不可信的新 orb。
func TestCreateUntrustedPassesFlagToPool(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.SetGitHub(&recordingAutomation{})
	prj := ids.New("prj")
	require.NoError(t, f.st.Q.CreateProject(f.ctx, db.CreateProjectParams{ID: prj, Name: "w", CreatedAt: 1, UpdatedAt: 1}))

	_, err := f.s.Create(f.ctx, CreateParams{Prompt: "x", ProjectID: prj, Automation: true, Untrusted: true})
	require.NoError(t, err)
	f.orbs.mu.Lock()
	defer f.orbs.mu.Unlock()
	require.Len(t, f.orbs.claims, 1)
	assert.True(t, f.orbs.claims[0].Untrusted)
	require.Len(t, f.orbs.creates, 1)
	assert.True(t, f.orbs.creates[0].Untrusted)
}

// M38 S3：没有接入 GitHub（s.gh == nil）时不可信线程失败关闭：github_agent_required，不建 orb、不建线程。
func TestCreateUntrustedWithoutGitHubFailsClosed(t *testing.T) {
	f := newFixture(t, Config{})
	_, err := f.s.Create(f.ctx, CreateParams{Prompt: "x", Automation: true, Untrusted: true})
	assert.Equal(t, CodeGithubAgentRequired, threadErrCode(t, err))
	assert.Empty(t, f.orbs.createCalls())
	var n int
	require.NoError(t, f.st.DB.QueryRowContext(f.ctx, `SELECT count(*) FROM threads`).Scan(&n))
	assert.Zero(t, n)
}

// M38 S3：父线程 untrusted = 1 时子线程继承——不用 Profile、orb 全自动、身份只用 Agent 账号、行上 untrusted = 1；
// 即使父 orb 本身没有全自动标记、身份是 user。
func TestCreateUntrustedInheritedByChild(t *testing.T) {
	f := newFixture(t, Config{})
	gh := &recordingAutomation{}
	f.s.SetGitHub(gh)
	prof := &defaultProfiles{}
	f.s.SetProfiles(prof)
	parentOrb := f.orb("ready")
	parentID := ids.Thread()
	require.NoError(t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: "work", ID: parentID, OrbID: &parentOrb, TitleSource: "auto",
		State: StateIdle, SessionDir: sessionDirOf(parentID), CreatedAt: 1, UpdatedAt: 1, Untrusted: true}))

	child, err := f.s.Create(f.ctx, CreateParams{Prompt: "child", ParentThreadID: parentID})
	require.NoError(t, err)
	require.Len(t, prof.explicit, 1)
	require.NotNil(t, prof.explicit[0])
	assert.Empty(t, *prof.explicit[0])
	calls := f.orbs.createCalls()
	require.Len(t, calls, 1)
	assert.Empty(t, calls[0].BrowserProfileID)
	assert.True(t, calls[0].Automation)
	assert.Equal(t, "agent", calls[0].GithubIdentity)
	assert.True(t, calls[0].Untrusted)
	assert.Equal(t, []bool{true}, gh.untrusted)
	row, err := f.st.Q.GetThread(f.ctx, child.ID)
	require.NoError(t, err)
	assert.True(t, row.Untrusted)

	// 继承后同样不能挂已有 orb 或显式 Profile
	_, err = f.s.Create(f.ctx, CreateParams{Prompt: "child", ParentThreadID: parentID, OrbID: parentOrb})
	assert.Equal(t, "invalid", threadErrCode(t, err))
}

// 只有 agent 真的在跑一轮时，新消息才排在后面；只剩后台任务或确认卡时立即开始，状态却仍是 working / awaiting_input。
func TestTurnAhead(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, _ := readyThread(f)
	ahead := func() bool {
		t.Helper()
		v, err := f.s.TurnAhead(f.ctx, th.id)
		require.NoError(t, err)
		return v
	}
	assert.False(t, ahead())
	f.frame(th, `{"type":"agent_start"}`)
	assert.True(t, ahead())
	th.mu.Lock()
	th.live.pendingAsync = true
	th.mu.Unlock()
	f.frame(th, `{"type":"agent_end"}`)
	th.mu.Lock()
	th.live.pendingAsync = true
	f.s.recompute(f.ctx, th)
	state := th.state
	th.mu.Unlock()
	require.Equal(t, StateWorking, state)
	assert.False(t, ahead(), "只剩后台任务")

	_, err := f.s.TurnAhead(f.ctx, ids.Thread())
	assert.ErrorIs(t, err, ErrNotFound)
}

// 控制面重启后按库里的「工作中」恢复：link 没回来时 agent 可能仍在跑，要等；回来了却没人启动它，就得靠新消息叫醒。
func TestTurnAheadAfterRestart(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	links := &toggleCtlOrbs{Orbs: f.s.orbs, orbID: orb}
	f.s.orbs = links
	th := f.thread(orb, StateWorking)
	ahead, err := f.s.TurnAhead(f.ctx, th.id)
	require.NoError(t, err)
	assert.True(t, ahead)
	links.ctl.Store(&link.Ctl{})
	ahead, err = f.s.TurnAhead(f.ctx, th.id)
	require.NoError(t, err)
	assert.False(t, ahead)
}

// M38 S3：消息已排队、orb 冻结待唤醒、状态仍是 idle 时 TurnSettled 为假；不存在的线程回 not_found。
func TestTurnSettledQueuedWhileFrozen(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("frozen"), StateIdle)
	ok, err := f.s.TurnSettled(f.ctx, th.id)
	require.NoError(t, err)
	assert.True(t, ok)

	_, err = f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "hello"}, nil)
	require.NoError(t, err)
	got, err := f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	assert.Equal(t, apigen.ThreadState(StateIdle), got.State)
	ok, err = f.s.TurnSettled(f.ctx, th.id)
	require.NoError(t, err)
	assert.False(t, ok)

	_, err = f.s.TurnSettled(f.ctx, ids.Thread())
	assert.ErrorIs(t, err, ErrNotFound)
}

// 不可信线程的 fork 仍不可信，它派生的子线程因此也是；旧的 fork 行上没有标记、只有 orb 带着，派生时同样认。
func TestForkKeepsUntrusted(t *testing.T) {
	src := newFixture(t, Config{}).scene()
	gh := &recordingAutomation{}
	src.s.SetGitHub(gh)
	src.chat("m1", []string{"A"}, nil)
	_, err := src.st.DB.ExecContext(src.ctx, `UPDATE threads SET untrusted = 1 WHERE id = ?`, src.scope)
	require.NoError(t, err)
	fork := src.fork("m1").scope
	row, err := src.st.Q.GetThread(src.ctx, fork)
	require.NoError(t, err)
	assert.True(t, row.Untrusted)

	child := func() bool {
		th, err := src.s.Create(src.ctx, CreateParams{Prompt: "child", ParentThreadID: fork})
		require.NoError(t, err)
		row, err := src.st.Q.GetThread(src.ctx, th.ID)
		require.NoError(t, err)
		return row.Untrusted
	}
	assert.True(t, child())

	orb := src.orb("ready")
	_, err = src.st.DB.ExecContext(src.ctx, `UPDATE threads SET untrusted = 0, orb_id = ? WHERE id = ?`, orb, fork)
	require.NoError(t, err)
	assert.False(t, child(), "对照：线程与 orb 都可信")
	_, err = src.st.DB.ExecContext(src.ctx, `UPDATE orbs SET untrusted = 1 WHERE id = ?`, orb)
	require.NoError(t, err)
	assert.True(t, child(), "旧的 fork：只有 orb 带着标记")
}
