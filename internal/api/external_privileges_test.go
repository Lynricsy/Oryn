package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/threads/threadstest"
)

// recordingOrbs 记下线程服务建 orb 与认领预热池的参数；认领交给真实的 orbs.Service（预热池的守卫在那里）。
type recordingOrbs struct {
	*threadstest.Orbs
	pool *orbs.Service

	mu      sync.Mutex
	creates []threads.OrbCreate
	claims  []threads.OrbCreate
}

func (r *recordingOrbs) Create(ctx context.Context, p threads.OrbCreate) (db.Orb, error) {
	r.mu.Lock()
	r.creates = append(r.creates, p)
	r.mu.Unlock()
	return r.Orbs.Create(ctx, p)
}

func (r *recordingOrbs) ClaimPool(ctx context.Context, p threads.OrbCreate) (db.Orb, bool) {
	r.mu.Lock()
	r.claims = append(r.claims, p)
	r.mu.Unlock()
	return r.pool.ClaimPool(ctx, orbs.CreateParams(p))
}

func (r *recordingOrbs) recorded() (creates, claims []threads.OrbCreate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]threads.OrbCreate(nil), r.creates...), append([]threads.OrbCreate(nil), r.claims...)
}

// projectDefaultProfiles 按 ResolveForNewOrb 的语义解析（explicit == nil → 项目默认 Profile），并记下收到的 explicit。
type projectDefaultProfiles struct {
	mu       sync.Mutex
	explicit []*string
}

func (p *projectDefaultProfiles) ResolveForNewOrb(_ context.Context, explicit *string, _ string, _ apigen.BrowserProfileMode) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if explicit != nil {
		explicit = new(*explicit)
	}
	p.explicit = append(p.explicit, explicit)
	if explicit == nil {
		return "bpf_default", nil
	}
	return *explicit, nil
}

func (p *projectDefaultProfiles) calls() []*string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*string(nil), p.explicit...)
}

// TestExternalThreadDropsOwnerPrivileges（M38 S6 反向权限）：在配了默认 Profile、开了预热池、配齐主人凭据的项目里用令牌
// 建线程，新线程拿不到主人的任何特权——不挂 Profile、全自动、GitHub 只用 Agent 槽位、不认领可信的池 orb、
// setup 计划里没有主人的密钥；orb 内派生的子线程与 webhook 形状的线程同样如此。
func TestExternalThreadDropsOwnerPrivileges(t *testing.T) {
	var rec *recordingOrbs
	e := newExternalEnvOrbs(t, func(st *store.Store, o *threadstest.Orbs) threads.Orbs {
		pool := orbs.New(orbs.Config{PublicURL: h2PublicURL, TokenKey: make([]byte, 32), Pool: config.Pool{MaxTotal: 4}}, st, jobs.New(st), nil, nil)
		t.Cleanup(pool.Close)
		rec = &recordingOrbs{Orbs: o, pool: pool}
		return rec
	})
	ctx := e.ctx
	prof := &projectDefaultProfiles{}
	e.th.SetProfiles(prof)

	const prj = "prj_01JCZ000000000000000000PRV"
	require.NoError(t, e.st.Q.CreateProject(ctx, db.CreateProjectParams{ID: prj, Name: "priv", CreatedAt: 1, UpdatedAt: 1,
		DefaultBrowserProfileID: new("bpf_default"), DefaultOrbType: new("medium"), WarmOrbs: new(int64(1)), Snapshots: new(true)}))
	_, err := e.st.DB.ExecContext(ctx, `UPDATE providers SET orb_types = ?`, apiSwapTypes)
	require.NoError(t, err)

	// 主人的凭据：全局 env 密钥、绑定主机的 proxy 密钥、项目环境变量、项目 Git 主机令牌；白名单为空
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	vault := secrets.NewVault(e.st, box)
	_, err = vault.Put(ctx, "G", "env", "global-secret-value", nil)
	require.NoError(t, err)
	_, err = vault.Put(ctx, "PX", "proxy", "proxy-secret-value", []string{"api.example.com"})
	require.NoError(t, err)
	_, err = vault.PutProject(ctx, prj, "P", "env", "project-secret-value", true)
	require.NoError(t, err)
	_, err = vault.PutProject(ctx, prj, "git/git.example.com/token", "proxy", "git-secret-value", true)
	require.NoError(t, err)
	setup := &orbs.DefaultSetup{Store: e.st, Vault: vault, PublicURL: h2PublicURL}
	secretValues := []string{"global-secret-value", "proxy-secret-value", "project-secret-value", "git-secret-value"}

	// 可信的池 orb：就绪、在池里，磁盘上有一个 canary（代表可信 setup 写下的凭据）
	poolOrb, err := rec.pool.Create(ctx, orbs.CreateParams{ProjectID: prj, Pool: true})
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(ctx, `UPDATE orbs SET state = 'ready', pool_state = 'idle' WHERE id = ?`, poolOrb.ID)
	require.NoError(t, err)
	canary := ids.Token("cny")
	require.NoError(t, os.MkdirAll(e.orbs.Home(poolOrb.ID), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(e.orbs.Home(poolOrb.ID), ".canary-pool"), []byte(canary), 0o600))

	// 第 1–4 项与第 8 项的断言：Profile、orb 标记、GitHub 身份、线程标记、池 orb 与磁盘、setup 计划
	dropsPrivileges := func(name, threadID string, explicit *string, create threads.OrbCreate) {
		t.Helper()
		require.NotNil(t, explicit, "%s: 不走项目默认 Profile", name)
		assert.Empty(t, *explicit, "%s: Profile 显式为空", name)
		assert.Empty(t, create.BrowserProfileID, name)
		assert.True(t, create.Automation, name)
		assert.True(t, create.Untrusted, name)
		assert.Equal(t, "agent", create.GithubIdentity, name)
		assert.Empty(t, create.SnapshotID, "%s: 不从项目快照起", name)
		assert.Empty(t, create.SnapshotOf, name)

		row, err := e.st.Q.GetThread(ctx, threadID)
		require.NoError(t, err)
		assert.True(t, row.Untrusted, "%s: 线程行 untrusted = 1", name)
		require.NotNil(t, row.OrbID, name)
		orb, err := e.st.Q.GetOrb(ctx, *row.OrbID)
		require.NoError(t, err)
		assert.True(t, orb.Automation, name)
		assert.True(t, orb.Untrusted, name)
		assert.Equal(t, "agent", orb.GithubIdentity, name)
		assert.Nil(t, orb.SnapshotOf, name)
		assert.Nil(t, orb.PoolState, name)
		assert.NotEqual(t, poolOrb.ID, orb.ID, "%s: 没有认领可信的池 orb", name)
		_, err = os.Stat(filepath.Join(e.orbs.Home(orb.ID), ".canary-pool"))
		assert.True(t, errors.Is(err, fs.ErrNotExist), "%s: 新 orb 的磁盘上没有可信 setup 的产物", name)

		plan, err := setup.Plan(ctx, orb)
		require.NoError(t, err, name)
		assert.NotContains(t, plan.Params.Env, "G", name)
		assert.NotContains(t, plan.Params.Env, "P", name)
		assert.NotContains(t, plan.Params.GitHosts, "git.example.com", name)
		assert.True(t, plan.Egress.Untrusted, "%s: 出站按不可信 orb 处理（proxy 占位符、/mcp/、/memory/ 回 403）", name)
		assert.Equal(t, egress.UntrustedAllow{}, plan.Egress.Allow, name)
		params, err := json.Marshal(plan.Params)
		require.NoError(t, err)
		for _, v := range secretValues {
			assert.NotContains(t, string(params), v, "%s: setup 参数不含主人凭据", name)
		}
	}

	_, secret := e.token("ci", extScopes, prj)
	th := e.create(secret, map[string]any{"message": "do the work", "project": "priv"})
	creates, claims := rec.recorded()
	require.Len(t, claims, 1)
	assert.True(t, claims[0].Untrusted, "认领预热池时带着不可信标记")
	pooled, err := e.st.Q.GetOrb(ctx, poolOrb.ID)
	require.NoError(t, err)
	require.Equal(t, orbs.PoolIdle, deref(pooled.PoolState), "令牌线程认领了可信的池 orb")
	require.Len(t, creates, 1, "令牌线程新建 orb")
	require.Len(t, prof.calls(), 1)
	dropsPrivileges("token thread", th.ID, prof.calls()[0], creates[0])
	assert.Equal(t, []bool{true}, e.gh.calls(), "GitHub 身份按不可信解析")

	// 第 7 项：orb 内 agent 经 ctl thread.create 建子线程（与 coord.onThreadCreate 同样的参数：来源头行 + 父线程 + 项目）
	child, err := e.th.Create(ctx, threads.CreateParams{Prompt: "[Oryn thread from " + th.ID + "]\nsub task", ParentThreadID: th.ID, ProjectID: prj})
	require.NoError(t, err)
	creates, _ = rec.recorded()
	require.Len(t, creates, 2)
	dropsPrivileges("child thread", child.ID, prof.calls()[1], creates[1])
	assert.Equal(t, []bool{true, true}, e.gh.calls())

	// 第 8 项的 webhook 形状：与 schedule.loop 的 webhook 运行相同（Automation && Untrusted，不传 Profile）
	hook, err := e.th.Create(ctx, threads.CreateParams{Prompt: "[Oryn webhook run]\nx", ProjectID: prj, Automation: true, Untrusted: true})
	require.NoError(t, err)
	creates, _ = rec.recorded()
	require.Len(t, creates, 3)
	dropsPrivileges("webhook thread", hook.ID, prof.calls()[2], creates[2])

	// 对照：可信 orb 的 setup 计划照常有这些凭据，上面的「没有」才有意义
	trusted, err := setup.Plan(ctx, db.Orb{ID: ids.Orb(), ProjectID: new(prj)})
	require.NoError(t, err)
	assert.Equal(t, "global-secret-value", trusted.Params.Env["G"])
	assert.Contains(t, trusted.Params.GitHosts, "git.example.com")

	// 第 6 项：令牌线程的 orb 走到 ready、回合结束后，池 orb 仍在池里，没有拍快照、没有发布项目快照
	e.waitStatus(secret, th.ID, apigen.ExternalThreadCompleted)
	still, err := e.st.Q.GetOrb(ctx, poolOrb.ID)
	require.NoError(t, err)
	assert.Equal(t, orbs.PoolIdle, deref(still.PoolState), "池 orb 仍在池里")
	assert.Empty(t, e.orbs.Snapshots(), "不可信 orb 不拍快照")
	snaps, err := e.st.Q.ListProjectSnapshotsByProject(ctx, prj)
	require.NoError(t, err)
	assert.Empty(t, snaps, "没有发布项目快照")

	// 第 5 项：Agent 槽位没连时建线程回 409 github_agent_required，不留下 orb 与线程
	var orbsBefore, threadsBefore int
	require.NoError(t, e.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM orbs`).Scan(&orbsBefore))
	require.NoError(t, e.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM threads`).Scan(&threadsBefore))
	e.gh.fail(errAgentRequired)
	r := e.do("POST", "/api/v1/external/threads", bearer(secret), map[string]any{"message": "x", "project": prj})
	assert.Equal(t, 409, r.status, string(r.body))
	assert.Equal(t, "github_agent_required", r.code(t))
	var orbsAfter, threadsAfter int
	require.NoError(t, e.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM orbs`).Scan(&orbsAfter))
	require.NoError(t, e.st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM threads`).Scan(&threadsAfter))
	assert.Equal(t, orbsBefore, orbsAfter, "没有留下 orb")
	assert.Equal(t, threadsBefore, threadsAfter, "没有留下线程")
	creates, _ = rec.recorded()
	assert.Len(t, creates, 3)

	// 对照：可信的全自动线程能认领这个池 orb，上面的「没认领」才有意义
	claimed, ok := rec.pool.ClaimPool(ctx, orbs.CreateParams{ProjectID: prj, GithubIdentity: "agent", Automation: true})
	require.True(t, ok, "池 orb 对可信线程是可认领的")
	assert.Equal(t, poolOrb.ID, claimed.ID)
}
