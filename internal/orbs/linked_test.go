package orbs

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// linkedOKResults 是假 orbd 对关联仓库清单的应答：每一项都克隆成功。
func linkedOKResults(items []apigen.LinkCtlLinkedRepo) []apigen.LinkCtlLinkedRepoResult {
	out := make([]apigen.LinkCtlLinkedRepoResult, 0, len(items))
	for _, it := range items {
		out = append(out, apigen.LinkCtlLinkedRepoResult{Mount: it.Mount, Ok: true, Head: new("abc123")})
	}
	return out
}

// linkedVault 在 gitVault 之上按项目给出 git 令牌主机。
type linkedVault struct {
	gitVault
	phosts map[string][]string
}

func (v linkedVault) ProjectGitHosts(pid string) ([]string, error) { return v.phosts[pid], nil }

// linkedStore 是关联仓库测试的库：一个 provider 与按需建的项目、orb。
type linkedStore struct {
	t  *testing.T
	st *store.Store
}

func newLinkedStore(t *testing.T) *linkedStore {
	t.Helper()
	ctx := context.Background()
	st := storetest.Open(t, ctx, t.TempDir())
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: "prov_1", Name: "local", TokenHash: "h", CreatedAt: 1}))
	return &linkedStore{t: t, st: st}
}

func (l *linkedStore) project(name string, mod func(*db.CreateProjectParams)) string {
	l.t.Helper()
	p := db.CreateProjectParams{ID: ids.New("prj"), Name: name, CreatedAt: 1, UpdatedAt: 1}
	if mod != nil {
		mod(&p)
	}
	require.NoError(l.t, l.st.Q.CreateProject(context.Background(), p))
	return p.ID
}

func (l *linkedStore) orb(project string) string {
	l.t.Helper()
	id := "orb-" + strings.ToLower(ids.New("x")[2:])
	require.NoError(l.t, l.st.Q.CreateOrb(context.Background(), db.CreateOrbParams{ID: id, ProviderID: "prov_1", Type: "small", Image: "img",
		State: StateReady, TokenHash: ids.Token("h"), CreatedAt: 1, ProjectID: &project}))
	return id
}

func (l *linkedStore) mount(orbID, project, name string) {
	l.t.Helper()
	_, err := l.st.Q.InsertOrbRepo(context.Background(), db.InsertOrbRepoParams{OrbID: orbID, ProjectID: project, MountName: name, CreatedAt: 1})
	require.NoError(l.t, err)
}

func (l *linkedStore) exec(q string, args ...any) {
	l.t.Helper()
	_, err := l.st.DB.Exec(q, args...)
	require.NoError(l.t, err)
}

func repoURL(u string) func(*db.CreateProjectParams) {
	return func(p *db.CreateProjectParams) { p.RepoUrl = &u }
}

// M53：挂载的关联仓库进 setup 参数与出站策略；托管的关联项目各一条托管路由；已归档或没有仓库的不下发；关联项目的令牌
// 主机并入；不可信 orb 一个都不挂。
func TestPlanLinkedRepos(t *testing.T) {
	ctx := context.Background()
	l := newLinkedStore(t)
	main := l.project("main", func(p *db.CreateProjectParams) { p.Hosted = true })
	core := l.project("core", func(p *db.CreateProjectParams) {
		p.RepoUrl, p.BaseBranch, p.ShallowClone = new("https://gitlab.com/team/core"), new("dev"), true
	})
	l.exec(`UPDATE projects SET github_prev_urls = '["https://gitlab.com/team/old-core"]' WHERE id = ?`, core)
	lib := l.project("lib", repoURL("https://github.com/acme/lib.git"))
	docs := l.project("docs", func(p *db.CreateProjectParams) { p.Hosted = true })
	old := l.project("old", repoURL("https://gitlab.com/team/old"))
	l.exec(`UPDATE projects SET archived_at = 5 WHERE id = ?`, old)
	empty := l.project("empty", nil)
	require.NoError(t, l.st.Q.UpsertProjectLink(ctx, db.UpsertProjectLinkParams{ProjectID: main, LinkedProjectID: core, MountName: "core", Note: "内核", Now: 1}))

	o := l.orb(main)
	for name, prj := range map[string]string{"core": core, "lib": lib, "docs": docs, "old": old, "empty": empty} {
		l.mount(o, prj, name)
	}
	d := &DefaultSetup{Store: l.st, PublicURL: "https://oryn.example.com",
		Vault: linkedVault{gitVault: gitVault{hosts: []string{"github.com"}}, phosts: map[string][]string{core: {"gitlab.com"}}}}
	p, err := d.Plan(ctx, db.Orb{ID: o, ProjectID: &main})
	require.NoError(t, err)

	docsURL := "https://oryn.example.com/git/" + docs + ".git"
	assert.Equal(t, []apigen.LinkCtlLinkedRepo{
		{Mount: "core", URL: "https://gitlab.com/team/core", Branch: new("dev"), BaseBranch: new("dev"), Shallow: true,
			PreviousUrls: []string{"https://gitlab.com/team/old-core"}, ProjectID: core, Name: "core",
			Repo: new("https://gitlab.com/team/core"), Note: new("内核")},
		{Mount: "docs", URL: docsURL, ProjectID: docs, Name: "docs"},
		{Mount: "lib", URL: "https://github.com/acme/lib.git", ProjectID: lib, Name: "lib", Repo: new("acme/lib")},
	}, p.Params.LinkedRepos, "已归档与没有仓库的不下发；托管项目不设分支、没有 repo 展示值")
	assert.Equal(t, map[string][]string{"gitlab.com": {"team/core"}, "github.com": {"acme/lib"}}, p.Egress.GitRepos)
	assert.Equal(t, []egress.HostedGitRoute{
		{Host: "oryn.example.com", Repo: "git/" + strings.ToLower(main), ProjectID: main},
		{Host: "oryn.example.com", Repo: "git/" + strings.ToLower(docs), ProjectID: docs},
	}, p.Egress.HostedGit)
	assert.Equal(t, slices.Sorted(slices.Values([]string{
		"github.com/acme/lib", "gitlab.com/team/core",
		"oryn.example.com/git/" + docs + ".git", "oryn.example.com/git/" + main + ".git",
	})), p.Params.GitHosts, "insteadOf 只覆盖挂载的仓库（gitlab.com 的令牌来自关联项目），托管仓库照常")

	// 主项目有自己的 https 仓库：与关联仓库一起放行
	app := l.project("app", repoURL("https://gitlab.com/team/app"))
	o2 := l.orb(app)
	l.mount(o2, core, "core")
	p, err = d.Plan(ctx, db.Orb{ID: o2, ProjectID: &app})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"gitlab.com": {"team/app", "team/core"}}, p.Egress.GitRepos)
	assert.Equal(t, []string{"gitlab.com/team/app", "gitlab.com/team/core"}, p.Params.GitHosts)
	assert.Empty(t, p.Egress.HostedGit)
	assert.Nil(t, p.Params.LinkedRepos[0].Note, "没有这条关联（已删除）时没有说明")

	// 不可信 orb 不挂载：不下发、不放行
	o3 := l.orb(main)
	l.mount(o3, core, "core")
	l.mount(o3, docs, "docs")
	p, err = d.Plan(ctx, db.Orb{ID: o3, ProjectID: &main, Untrusted: true})
	require.NoError(t, err)
	assert.Empty(t, p.Params.LinkedRepos)
	assert.Empty(t, p.Egress.GitRepos)
	assert.Len(t, p.Egress.HostedGit, 1, "只有主项目的托管路由")
}

// 种子：还没有线程的池 orb 带上项目缺省挂载的关联仓库（已挂载的不重复、不缺省挂载与已归档的不带），并随之放行；
// 线程的 orb 不带种子；配置哈希两边一样（池 orb 与快照才能被线程的 orb 认领、选用）。
func TestPlanLinkedSeeds(t *testing.T) {
	ctx := context.Background()
	l := newLinkedStore(t)
	main := l.project("main", repoURL("https://github.com/acme/main"))
	core := l.project("core", repoURL("https://github.com/acme/core"))
	lib := l.project("lib", repoURL("https://github.com/acme/lib"))
	tools := l.project("tools", repoURL("https://github.com/acme/tools"))
	old := l.project("old", repoURL("https://github.com/acme/old"))
	l.exec(`UPDATE projects SET archived_at = 5 WHERE id = ?`, old)
	for _, lk := range []struct {
		id, name string
		auto     bool
	}{{core, "core", true}, {lib, "lib", true}, {tools, "tools", false}, {old, "old", true}} {
		require.NoError(t, l.st.Q.UpsertProjectLink(ctx, db.UpsertProjectLinkParams{ProjectID: main, LinkedProjectID: lk.id, MountName: lk.name, AutoMount: lk.auto, Now: 1}))
	}
	d := &DefaultSetup{Store: l.st, Vault: linkedVault{gitVault: gitVault{hosts: []string{"github.com"}}}}

	pool := l.orb(main)
	l.mount(pool, lib, "lib")
	p, err := d.Plan(ctx, db.Orb{ID: pool, ProjectID: &main, PoolState: new(PoolWarming)})
	require.NoError(t, err)
	require.Len(t, p.Params.LinkedSeeds, 1)
	assert.Equal(t, "core", p.Params.LinkedSeeds[0].Mount)
	assert.Equal(t, "https://github.com/acme/core", p.Params.LinkedSeeds[0].URL)
	assert.ElementsMatch(t, []string{"acme/core", "acme/lib", "acme/main"}, p.Egress.GitRepos["github.com"])

	thread := l.orb(main)
	tp, err := d.Plan(ctx, db.Orb{ID: thread, ProjectID: &main})
	require.NoError(t, err)
	assert.Empty(t, tp.Params.LinkedSeeds)
	assert.Equal(t, p.ConfigHash, tp.ConfigHash)

	// 缺省挂载变了：哈希跟着变
	require.NoError(t, l.st.Q.UpsertProjectLink(ctx, db.UpsertProjectLinkParams{ProjectID: main, LinkedProjectID: tools, MountName: "tools", AutoMount: true, Now: 2}))
	tp2, err := d.Plan(ctx, db.Orb{ID: thread, ProjectID: &main})
	require.NoError(t, err)
	assert.NotEqual(t, tp.ConfigHash, tp2.ConfigHash)
}

func TestPlanReboundRepo(t *testing.T) {
	l := newLinkedStore(t)
	main := l.project("main", repoURL("https://github.com/acme/main"))
	core := l.project("core", repoURL("https://github.com/acme/core"))
	require.NoError(t, l.st.Q.UpsertProjectLink(t.Context(), db.UpsertProjectLinkParams{
		ProjectID: main, LinkedProjectID: core, MountName: "core", AutoMount: true, Now: 1,
	}))
	d := &DefaultSetup{Store: l.st}
	pool := db.Orb{ID: l.orb(main), ProjectID: &main, PoolState: new(PoolWarming)}
	work := db.Orb{ID: l.orb(main), ProjectID: &main}
	l.mount(work.ID, core, "core")
	l.exec(`UPDATE projects SET github_repo_id = 42 WHERE id = ?`, core)
	before, err := d.Plan(t.Context(), pool)
	require.NoError(t, err)
	l.exec(`UPDATE projects SET github_bind_status = 'not_found' WHERE id = ?`, core)
	for _, o := range []db.Orb{pool, work} {
		p, err := d.Plan(t.Context(), o)
		assert.Error(t, err)
		assert.Empty(t, p.Params.LinkedRepos)
		assert.Empty(t, p.Params.LinkedSeeds)
	}
	l.exec(`UPDATE projects SET github_repo_id = 99, github_bind_status = NULL WHERE id = ?`, core)
	after, err := d.Plan(t.Context(), pool)
	require.NoError(t, err)
	assert.NotEqual(t, before.ConfigHash, after.ConfigHash, "关联仓库换绑后不能认领旧环境")
	l.exec(`UPDATE projects SET github_repo_id = 100 WHERE id = ?`, main)
	changed, err := d.Plan(t.Context(), pool)
	require.NoError(t, err)
	assert.NotEqual(t, after.ConfigHash, changed.ConfigHash, "主仓库换绑后不能认领旧环境")
}

func TestGitInsteadOfRepos(t *testing.T) {
	repos := []gitRepo{{"gitlab.com", "b/c"}, {"gitlab.com", "a/b"}, {"github.com", "x/y"}, {"gitlab.com", "a/b"}}
	assert.Equal(t, []string{"gitlab.com/a/b", "gitlab.com/b/c"}, gitInsteadOf(repos, []string{"GitLab.com"}))
	assert.Empty(t, gitInsteadOf(repos, nil))
	assert.Equal(t, []string{"a.example", "b.example"}, gitInsteadOf(nil, []string{"b.example", "a.example"}))
}

// M53：同一主机上，请求关联仓库时用关联项目的令牌；主仓库、别的仓库与仓库未知时用主项目的；读挂载失败时拒绝。
func TestEgressResolverLinkedGitToken(t *testing.T) {
	l := newLinkedStore(t)
	a := l.project("app", repoURL("https://gitlab.com/team/app"))
	b := l.project("core", repoURL("https://gitlab.com/Team/Core.git"))
	c := l.project("tools", repoURL("https://gitlab.com/team/tools"))
	o := l.orb(a)
	l.mount(o, b, "core")
	l.mount(o, c, "tools")
	v := gitVault{project: map[string]string{a + "/gitlab.com": "atok", b + "/gitlab.com": "btok"}}
	r := egressResolver{s: &Service{st: l.st, secrets: v}, orbID: o}
	get := func(repo string) string {
		t.Helper()
		tok, ok := r.GitToken("gitlab.com", repo)
		if !ok {
			return "<denied>"
		}
		return tok
	}
	assert.Equal(t, "btok", get("team/core"))
	assert.Equal(t, "atok", get("team/app"))
	assert.Equal(t, "atok", get("team/other"))
	assert.Equal(t, "atok", get(""))
	assert.Equal(t, "tok", get("team/tools"), "关联项目没有自己的令牌时回落全局")

	require.NoError(t, l.st.Close())
	assert.Equal(t, "<denied>", get("team/core"))
}

// 写连接被占住（写事务卡在磁盘上）时，出站代理为一次请求做的判定与取凭据照常完成：联网同意、模型密钥、git 令牌、记忆调用方。
func TestEgressResolverDuringWriteStall(t *testing.T) {
	ctx := context.Background()
	l := newLinkedStore(t)
	a := l.project("app", repoURL("https://gitlab.com/team/app"))
	b := l.project("core", repoURL("https://gitlab.com/team/core"))
	o := l.orb(a)
	l.mount(o, b, "core")
	tid := ids.Thread()
	require.NoError(t, l.st.Q.CreateThread(ctx, db.CreateThreadParams{ID: tid, ProjectID: &a, OrbID: &o, Title: "t", TitleSource: "auto",
		State: "idle", SessionDir: "d", CreatedAt: 1, UpdatedAt: 1, Kind: "work"}))
	require.NoError(t, l.st.Q.CreateOwner(ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
	_, err := l.st.Q.SetOwnerAiConsent(ctx, db.SetOwnerAiConsentParams{ConsentedAt: new(int64(1)), Recipients: `["web:public"]`})
	require.NoError(t, err)
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	v := secrets.NewVault(l.st, box)
	key, err := v.Put(ctx, "omp/models/gw/apiKey", secrets.ModeProxy, "sk-one", nil)
	require.NoError(t, err)
	_, err = v.Put(ctx, secrets.GitTokenName("gitlab.com"), secrets.ModeProxy, "gtok", nil)
	require.NoError(t, err)
	r := egressResolver{s: &Service{st: l.st, secrets: v, webConsent: aiconsent.NewGate(l.st).Check}, orbID: o}

	tx, err := l.st.DB.BeginTx(ctx, nil)
	require.NoError(t, err)
	done := make(chan struct{})
	// 先放开写连接、等读取结束再返回：失败时不留下还在用库的协程
	defer func() { _ = tx.Rollback(); <-done }()
	go func() {
		defer close(done)
		assert.NoError(t, r.WebConsent())
		val, _, err := r.SecretByID(context.Background(), key.ID)
		assert.NoError(t, err)
		assert.Equal(t, "sk-one", val)
		tok, ok := r.GitToken("gitlab.com", "team/core")
		assert.True(t, ok)
		assert.Equal(t, "gtok", tok)
		c, err := r.Caller(tid)
		assert.NoError(t, err)
		assert.Equal(t, tid, c.ThreadID)
	}()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Error("出站判定排在写事务后面")
	}
}

// M53：挂载了某个项目的 orb 在该项目门禁变化时一起作废出站策略缓存。
func TestInvalidateProjectPoliciesLinked(t *testing.T) {
	l := newLinkedStore(t)
	a, b := l.project("a", nil), l.project("b", nil)
	oa, ob, other := l.orb(a), l.orb(b), l.orb(a)
	l.mount(oa, b, "b")
	s := &Service{st: l.st, policies: map[string]egress.Policy{oa: {}, ob: {}, other: {}}}
	s.InvalidateProjectPolicies(context.Background(), b)
	assert.NotContains(t, s.policies, oa, "挂载了 b")
	assert.NotContains(t, s.policies, ob, "属于 b")
	assert.Contains(t, s.policies, other)
}

// orbRepos 按挂载名返回 orb 的挂载状态与错误。
func orbRepos(t *testing.T, st *store.Store, orbID string) map[string]string {
	t.Helper()
	rows, err := st.Q.ListOrbRepos(context.Background(), orbID)
	require.NoError(t, err)
	out := map[string]string{}
	for _, r := range rows {
		out[r.MountName] = r.State
		if r.Error != nil {
			out[r.MountName] += ":" + *r.Error
		}
	}
	return out
}

// linkedEvents 记录 EventLinkedRepos 的 orb。
type linkedEvents struct {
	mu   sync.Mutex
	orbs []string
}

func (le *linkedEvents) count(orbID string) int {
	le.mu.Lock()
	defer le.mu.Unlock()
	n := 0
	for _, o := range le.orbs {
		if o == orbID {
			n++
		}
	}
	return n
}

func watchLinked(e *m11Env) *linkedEvents {
	le := &linkedEvents{}
	e.svc.Subscribe(func(ev Event) {
		if ev.Kind == EventLinkedRepos {
			le.mu.Lock()
			le.orbs = append(le.orbs, ev.OrbID)
			le.mu.Unlock()
		}
	})
	return le
}

// spawnUnconnected 建一台项目 orb 但先不让 orbd 连上：spawn 完成后停在 connecting，挂载写好再 connect（runPhase 的
// setup 参数一定带上挂载）。
func (e *m11Env) spawnUnconnected(prj string) db.Orb {
	e.t.Helper()
	e.drv.mu.Lock()
	e.drv.noConnect = true
	e.drv.mu.Unlock()
	o, err := e.svc.Create(context.Background(), CreateParams{ProjectID: prj})
	require.NoError(e.t, err)
	e.waitState(o.ID, StateConnecting, 10*time.Second)
	e.drv.mu.Lock()
	e.drv.noConnect = false
	e.drv.mu.Unlock()
	return o
}

func noSnapshots(c *Config) { c.Snapshots.Enabled = false }

// M53：可能发布快照时 setup.run 推迟 resume，关联仓库步骤也随之推迟（快照里没有关联仓库）：setup.run 之后挂载仍是
// pending，resume.run 应答之后才是 ready；不需要另外的 linked.apply。
func TestRunPhaseLinkedDeferResume(t *testing.T) {
	e := newM11Env(t, []string{FeatureRepoUpdate, FeatureSetupDeferResume, FeatureLinkedRepos}, true, nil)
	ctx := context.Background()
	prj, core := e.project("app", nil), e.project("core", nil)
	release := e.gateSnapshots()
	o := e.spawnUnconnected(prj)
	unlock := e.svc.lockLinked(o.ID) // MountLinked 的后台同步等到 ready 之后才轮到
	require.NoError(t, e.svc.MountLinked(ctx, o.ID, []LinkedMount{{ProjectID: core, MountName: "core"}}))
	require.NoError(t, e.drv.orbd(o.ID).connect())
	e.waitBuilding(prj)
	calls := e.setupCalls(o.ID)
	require.Len(t, calls, 1)
	require.Len(t, calls[0].LinkedRepos, 1)
	assert.Equal(t, "core", calls[0].LinkedRepos[0].Mount)
	assert.Equal(t, map[string]string{"core": "pending"}, orbRepos(t, e.st, o.ID), "deferResume 的 setup.run 不克隆")
	release()
	e.waitState(o.ID, StateReady, 10*time.Second)
	assert.Equal(t, map[string]string{"core": "ready"}, orbRepos(t, e.st, o.ID))
	unlock()
	assert.Never(t, func() bool { return slices.Contains(e.drv.orbd(o.ID).methods(), "linked.apply") }, 300*time.Millisecond, 10*time.Millisecond)
}

// M53：阶段进行中才写入的挂载（Plan 之后）在进 ready 之前补一次 linked.apply；已在 Plan 里的随 setup.run 回写。
func TestRunPhaseLinkedPendingBeforeReady(t *testing.T) {
	e := newM11Env(t, []string{FeatureRepoUpdate, FeatureLinkedRepos}, true, noSnapshots)
	ctx := context.Background()
	prj, core, lib := e.project("app", nil), e.project("core", nil), e.project("lib", nil)
	le := watchLinked(e)
	o := e.spawnUnconnected(prj)
	require.NoError(t, e.svc.MountLinked(ctx, o.ID, []LinkedMount{{ProjectID: core, MountName: "core"}}))
	var once sync.Once
	e.beforeSetup.Store(func(orbID, method string) {
		once.Do(func() {
			require.NoError(t, e.svc.MountLinked(ctx, orbID, []LinkedMount{{ProjectID: lib, MountName: "lib"}}))
		})
	})
	require.NoError(t, e.drv.orbd(o.ID).connect())
	e.waitState(o.ID, StateReady, 10*time.Second)
	assert.Equal(t, map[string]string{"core": "ready", "lib": "ready"}, orbRepos(t, e.st, o.ID))
	assert.Equal(t, []string{"setup.run", "linked.apply"}, e.drv.orbd(o.ID).methods())
	raw, ok := e.drv.orbd(o.ID).call("linked.apply")
	require.True(t, ok)
	assert.Contains(t, string(raw), `"mount":"lib"`)
	assert.Contains(t, string(raw), `"mount":"core"`, "linked.apply 带完整清单")
	assert.GreaterOrEqual(t, le.count(o.ID), 3, "两次写入与回写各发布一次")
}

// 种子：预热池 orb 的 setup.run 带着种子发出之后才被线程认领（认领 warming 只清 pool_state，不重跑本阶段）。不论线程
// 挂了几个，进 ready 之前都按最新的 orb 补一次不带种子的 linked.apply，让 orbd 删掉没挂载的种子。
func TestRunPhaseSeedsClaimedDuringSetup(t *testing.T) {
	for _, tc := range []struct {
		name  string
		mount bool
	}{{"一个都没挂", false}, {"只挂了别的", true}} {
		t.Run(tc.name, func(t *testing.T) {
			// 手工建的池环境在 setup.run 时才认领，不能让目标为零的自动对账提前收走。
			e := newM11Env(t, []string{FeatureRepoUpdate, FeatureLinkedRepos}, false, noSnapshots)
			ctx := context.Background()
			prj, core, lib := e.project("app", nil), e.project("core", nil), e.project("lib", nil)
			require.NoError(t, e.st.Q.UpsertProjectLink(ctx, db.UpsertProjectLinkParams{ProjectID: prj, LinkedProjectID: core, MountName: "core", AutoMount: true, Now: 1}))
			e.drv.mu.Lock()
			e.drv.noConnect = true
			e.drv.mu.Unlock()
			o, err := e.svc.Create(ctx, CreateParams{ProjectID: prj, Pool: true})
			require.NoError(t, err)
			e.waitState(o.ID, StateConnecting, 10*time.Second)
			e.drv.mu.Lock()
			e.drv.noConnect = false
			e.drv.mu.Unlock()
			var once sync.Once
			e.beforeSetup.Store(func(orbID, method string) {
				once.Do(func() {
					require.True(t, e.svc.claimWarming(ctx, orbID, "user", false))
					if tc.mount {
						require.NoError(t, e.svc.MountLinked(ctx, orbID, []LinkedMount{{ProjectID: lib, MountName: "lib"}}))
					}
				})
			})
			require.NoError(t, e.drv.orbd(o.ID).connect())
			e.waitState(o.ID, StateReady, 10*time.Second)

			calls := e.setupCalls(o.ID)
			require.Len(t, calls, 1)
			require.Len(t, calls[0].LinkedSeeds, 1, "setup.run 是认领之前生成的，带着种子")
			raw, ok := e.drv.orbd(o.ID).call("linked.apply")
			require.True(t, ok, "进 ready 之前补一次 linked.apply")
			var p apigen.LinkCtlSetupRunParams
			require.NoError(t, json.Unmarshal(raw, &p))
			assert.Empty(t, p.LinkedSeeds, "按认领后的 orb 生成：不再保留种子")
			if tc.mount {
				require.Len(t, p.LinkedRepos, 1)
				assert.Equal(t, "lib", p.LinkedRepos[0].Mount)
			} else {
				assert.Empty(t, p.LinkedRepos)
			}
			got, err := e.svc.Get(ctx, o.ID)
			require.NoError(t, err)
			assert.Nil(t, got.PoolState, "认领之后不回到池")
		})
	}
}

// M53：orbd 没有 linked-repos 时不下发清单，pending 的挂载置为 failed（orb_too_old）。
func TestRunPhaseLinkedOrbTooOld(t *testing.T) {
	e := newM11Env(t, []string{FeatureRepoUpdate}, true, noSnapshots)
	ctx := context.Background()
	prj, core := e.project("app", nil), e.project("core", nil)
	o := e.spawnUnconnected(prj)
	require.NoError(t, e.svc.MountLinked(ctx, o.ID, []LinkedMount{{ProjectID: core, MountName: "core"}}))
	require.NoError(t, e.drv.orbd(o.ID).connect())
	e.waitState(o.ID, StateReady, 10*time.Second)
	assert.Equal(t, map[string]string{"core": "failed:orb_too_old"}, orbRepos(t, e.st, o.ID))
	assert.Empty(t, e.setupCalls(o.ID)[0].LinkedRepos)
	assert.NotContains(t, e.drv.orbd(o.ID).methods(), "linked.apply")
}

// M53：ready 的 orb 上中途挂载：MountLinked 在后台 SyncLinked（linked.apply）并回写；挂载上限与挂载名冲突不写入任何一条；
// 已挂载的项目再挂一次是空操作。
func TestMountLinkedReadyOrb(t *testing.T) {
	e := newM11Env(t, []string{FeatureRepoUpdate, FeatureLinkedRepos}, true, noSnapshots)
	ctx := context.Background()
	prj := e.project("app", nil)
	o := e.createReady(CreateParams{ProjectID: prj})
	le := watchLinked(e)
	core := e.project("core", nil)
	require.NoError(t, e.svc.MountLinked(ctx, o.ID, []LinkedMount{{ProjectID: core, MountName: "core"}}))
	require.Eventually(t, func() bool { return orbRepos(t, e.st, o.ID)["core"] == "ready" }, 5*time.Second, 20*time.Millisecond)
	assert.Contains(t, e.drv.orbd(o.ID).methods(), "linked.apply")
	assert.Equal(t, StateReady, mustOrb(t, e, o.ID).State)
	assert.Eventually(t, func() bool { return le.count(o.ID) >= 2 }, 5*time.Second, 20*time.Millisecond, "写入与回写各发布一次")

	// 已挂载：空操作，不再同步
	n := len(e.drv.orbd(o.ID).methods())
	require.NoError(t, e.svc.MountLinked(ctx, o.ID, []LinkedMount{{ProjectID: core, MountName: "core"}}))
	assert.Len(t, e.drv.orbd(o.ID).methods(), n)

	other := e.project("other", nil)
	err := e.svc.MountLinked(ctx, o.ID, []LinkedMount{{ProjectID: other, MountName: "core"}})
	assert.ErrorIs(t, err, ErrMountNameTaken)

	var more []LinkedMount
	for i := range MaxLinkedMounts {
		name := "m" + string(rune('a'+i))
		more = append(more, LinkedMount{ProjectID: e.project(name, nil), MountName: name})
	}
	err = e.svc.MountLinked(ctx, o.ID, more)
	assert.True(t, errors.Is(err, ErrMountLimit), "1 + 8 > 8：%v", err)
	assert.Len(t, orbRepos(t, e.st, o.ID), 1, "超限时一条也不写")
	require.NoError(t, e.svc.MountLinked(ctx, o.ID, more[:MaxLinkedMounts-1]))
	assert.Len(t, orbRepos(t, e.st, o.ID), MaxLinkedMounts)
}

// M53：CopyLinked 把挂载清单复制给接替的 orb，新行一律 pending；SyncLinked 对不是 ready 的 orb 什么也不做。
func TestCopyLinked(t *testing.T) {
	e := newM11Env(t, []string{FeatureRepoUpdate, FeatureLinkedRepos}, true, noSnapshots)
	ctx := context.Background()
	prj, core := e.project("app", nil), e.project("core", nil)
	src := e.createReady(CreateParams{ProjectID: prj})
	require.NoError(t, e.svc.MountLinked(ctx, src.ID, []LinkedMount{{ProjectID: core, MountName: "core"}}))
	require.Eventually(t, func() bool { return orbRepos(t, e.st, src.ID)["core"] == "ready" }, 5*time.Second, 20*time.Millisecond)

	dst := e.spawnUnconnected(prj)
	require.NoError(t, e.svc.CopyLinked(ctx, src.ID, dst.ID))
	require.NoError(t, e.svc.CopyLinked(ctx, src.ID, dst.ID), "幂等")
	assert.Equal(t, map[string]string{"core": "pending"}, orbRepos(t, e.st, dst.ID))
	require.NoError(t, e.svc.SyncLinked(ctx, dst.ID))
	assert.Equal(t, map[string]string{"core": "pending"}, orbRepos(t, e.st, dst.ID), "还没 ready")
	require.NoError(t, e.drv.orbd(dst.ID).connect())
	e.waitState(dst.ID, StateReady, 10*time.Second)
	assert.Equal(t, map[string]string{"core": "ready"}, orbRepos(t, e.st, dst.ID))
}
