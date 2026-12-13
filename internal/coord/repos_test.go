package coord

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/links"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// linkedEnv 是 M53 关联仓库的测试环境：主项目 main 关联 core（缺省挂载，挂载名 core）与 docs（不缺省挂载）；
// archived 是已归档的关联项目（挂载名 old）。
type linkedEnv struct {
	*env
	main, core, docs, archived string
}

func newLinkedEnv(t *testing.T) *linkedEnv {
	t.Helper()
	e := newEnv(t, true)
	le := &linkedEnv{env: e, main: ids.New("prj"), core: ids.New("prj"), docs: ids.New("prj"), archived: ids.New("prj")}
	for _, p := range []db.CreateProjectParams{
		{ID: le.main, Name: "main", RepoUrl: new("https://github.com/acme/main"), CreatedAt: 1, UpdatedAt: 1},
		{ID: le.core, Name: "core", RepoUrl: new("https://github.com/acme/core"), CreatedAt: 1, UpdatedAt: 1},
		{ID: le.docs, Name: "docs", RepoUrl: new("https://git.example.com/acme/docs.git"), CreatedAt: 1, UpdatedAt: 1},
		{ID: le.archived, Name: "old", RepoUrl: new("https://github.com/acme/old"), CreatedAt: 1, UpdatedAt: 1},
	} {
		require.NoError(t, e.st.Q.CreateProject(e.ctx, p))
	}
	ls := links.New(links.Config{}, e.st)
	for _, l := range []struct {
		to, name string
		auto     bool
	}{{le.core, "core", true}, {le.docs, "docs", false}, {le.archived, "old", false}} {
		_, err := ls.Put(e.ctx, le.main, l.to, apigen.PutProjectLinkRequest{MountName: new(l.name), AutoMount: new(l.auto), Note: new("about " + l.name)})
		require.NoError(t, err)
	}
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE projects SET archived_at = 1 WHERE id = ?`, le.archived)
	require.NoError(t, err)
	e.th.SetLinks(ls)
	return le
}

// mount 直接写一条挂载（state 为 pending / ready / failed）。
func (le *linkedEnv) mount(orbID, projectID, name, state string) {
	le.t.Helper()
	_, err := le.st.Q.InsertOrbRepo(le.ctx, db.InsertOrbRepoParams{OrbID: orbID, ProjectID: projectID, MountName: name, CreatedAt: 1})
	require.NoError(le.t, err)
	require.NoError(le.t, le.st.Q.SetOrbRepoState(le.ctx, db.SetOrbRepoStateParams{OrbID: orbID, MountName: name, State: state}))
}

func (le *linkedEnv) mounted(orbID string) map[string]string {
	le.t.Helper()
	rows, err := le.st.Q.ListOrbRepos(le.ctx, orbID)
	require.NoError(le.t, err)
	out := map[string]string{}
	for _, r := range rows {
		out[r.MountName] = r.State
	}
	return out
}

// repo.list：已挂载的（含失败原因）与主项目里可用、还没挂的关联；已归档的关联项目不列为可挂。
func TestOnRepoList(t *testing.T) {
	le := newLinkedEnv(t)
	x := le.newOrb()
	th := le.threadOn(x, "", le.main, "")
	le.mount(x, le.core, "core", "ready")

	out, err := le.c.onRepoList(le.ctx, x, raw(apigen.LinkCtlRepoListParams{ThreadID: th.ID}))
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlRepoListResult{
		Mounted:   []apigen.LinkCtlRepoMounted{{Name: "core", Path: "~/workspace/linked/core", Project: "core", Repo: new("acme/core"), State: apigen.LinkCtlRepoMountedStateReady}},
		Available: []apigen.LinkCtlRepoAvailable{{Name: "docs", Project: "docs", Repo: new("https://git.example.com/acme/docs.git"), Note: "about docs"}},
	}, out)
	assert.Empty(t, le.actions(), "只读不审计")

	_, err = le.c.onRepoList(le.ctx, le.newOrb(), raw(apigen.LinkCtlRepoListParams{ThreadID: th.ID}))
	assert.Equal(t, CodeForbidden, ctlCode(t, err), "调用方不属于发起 link 的 orb")
	noProject := le.threadOn(x, "", "", "")
	_, err = le.c.onRepoList(le.ctx, x, raw(apigen.LinkCtlRepoListParams{ThreadID: noProject.ID}))
	assert.Equal(t, CodeInvalid, ctlCode(t, err))
}

// repo.add：挂上主项目的关联并读回状态（替身不克隆，停在 pending；已挂载的原样返回现有状态）；不在关联里、对方已归档、
// orb 已挂满 → invalid_params；不可信与全自动线程 → forbidden；每线程每小时 6 次；通过前置检查的调用都记审计。
func TestOnRepoAdd(t *testing.T) {
	le := newLinkedEnv(t)
	x := le.newOrb()
	th := le.threadOn(x, "", le.main, "")
	add := func(orb, thread, name string) (any, error) {
		return le.c.onRepoAdd(le.ctx, orb, raw(apigen.LinkCtlRepoAddParams{ThreadID: thread, Name: name}))
	}

	out, err := add(x, th.ID, "docs")
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlRepoAddResult{Name: "docs", Path: "~/workspace/linked/docs", State: apigen.LinkCtlRepoAddResultStatePending}, out)
	assert.Equal(t, map[string]string{"docs": "pending"}, le.mounted(x))
	acts := le.actions()
	require.Len(t, acts, 1)
	assert.Equal(t, string(apigen.ActionRepoAdd), acts[0].Action)
	assert.Equal(t, string(apigen.ActorKindAgent), acts[0].ActorKind)
	assert.Equal(t, th.ID, deref(acts[0].ActorThreadID))
	assert.Equal(t, "docs", acts[0].Summary)
	assert.True(t, acts[0].Ok)

	// 克隆完成后再 add：原样返回现有状态，不新增挂载
	require.NoError(t, le.orbs.SetLinkedState(le.ctx, x, "docs", "ready", nil))
	out, err = add(x, th.ID, "docs")
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlRepoAddResultStateReady, out.(apigen.LinkCtlRepoAddResult).State)
	require.NoError(t, le.orbs.SetLinkedState(le.ctx, x, "docs", "failed", new("git clone: not found")))
	out, err = add(x, th.ID, "docs")
	require.NoError(t, err)
	assert.Equal(t, apigen.LinkCtlRepoAddResult{Name: "docs", Path: "~/workspace/linked/docs", State: apigen.LinkCtlRepoAddResultStateFailed,
		Error: new("git clone: not found")}, out)

	for name, mount := range map[string]string{"不在关联里": "nope", "对方已归档": "old"} {
		_, err = add(x, th.ID, mount)
		assert.Equal(t, "invalid_params", ctlCode(t, err), name)
	}
	acts = le.actions()
	require.Len(t, acts, 5)
	assert.False(t, acts[0].Ok, "失败的调用也记审计")

	// 每线程每小时 6 次（上面已用掉 5 次）
	_, err = add(x, th.ID, "docs")
	require.NoError(t, err)
	_, err = add(x, th.ID, "docs")
	assert.Equal(t, CodeRateLimited, ctlCode(t, err))
	le.clk.Add(time.Hour)
	_, err = add(x, th.ID, "docs")
	require.NoError(t, err, "一小时后恢复")

	// orb 已挂满、挂载名被另一个项目占用（替身按 orbs.Service 的哨兵错误返回）
	for _, merr := range []error{orbs.ErrMountLimit, orbs.ErrMountNameTaken} {
		le.orbs.FailMount(merr)
		_, err = add(x, th.ID, "core")
		assert.Equal(t, "invalid_params", ctlCode(t, err), merr.Error())
		le.clk.Add(time.Hour)
	}
	le.orbs.FailMount(nil)

	// 不可信线程、不可信 orb、全自动 orb：forbidden，不记审计
	n := len(le.actions())
	ut := le.threadOn(le.newOrb(), "", le.main, "")
	_, err = le.st.DB.ExecContext(le.ctx, `UPDATE threads SET untrusted = 1 WHERE id = ?`, ut.ID)
	require.NoError(t, err)
	uo := le.newOrb()
	uoth := le.threadOn(uo, "", le.main, "")
	_, err = le.st.DB.ExecContext(le.ctx, `UPDATE orbs SET untrusted = 1 WHERE id = ?`, uo)
	require.NoError(t, err)
	auto := le.newOrb()
	ath := le.threadOn(auto, "", le.main, "")
	le.setAutomation(auto)
	for name, c := range map[string]db.Thread{"不可信线程": ut, "不可信 orb": uoth, "全自动": ath} {
		_, err = add(*c.OrbID, c.ID, "core")
		assert.Equal(t, CodeForbidden, ctlCode(t, err), name)
	}
	assert.Len(t, le.actions(), n)
	assert.Empty(t, le.mounted(auto))
}

// thread.create 的 linked：省略 = 项目的缺省挂载；[] = 不挂；给挂载名 = 按名挂；不在关联里的名字 → invalid。
func TestOnThreadCreateLinked(t *testing.T) {
	le := newLinkedEnv(t)
	x := le.newOrb()
	caller := le.threadOn(x, "", le.main, "")
	create := func(linked *[]string) (string, error) {
		out, err := le.c.onThreadCreate(le.ctx, x, raw(apigen.LinkCtlThreadCreateParams{ThreadID: caller.ID, Prompt: "做", Linked: linked}))
		if err != nil {
			return "", err
		}
		row := le.row(out.(apigen.LinkCtlThreadInfo).ID)
		require.NotNil(t, row.OrbID)
		return *row.OrbID, nil
	}
	orb, err := create(nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"core": "pending"}, le.mounted(orb), "省略：缺省挂载")
	orb, err = create(&[]string{"docs"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"docs": "pending"}, le.mounted(orb))

	// `[]` 须原样送达（不能被 omitempty 吃成省略）
	out, err := le.c.onThreadCreate(le.ctx, x, json.RawMessage(`{"threadId":"`+caller.ID+`","prompt":"做","linked":[]}`))
	require.NoError(t, err)
	row := le.row(out.(apigen.LinkCtlThreadInfo).ID)
	assert.Empty(t, le.mounted(*row.OrbID), "[]：不挂")

	_, err = create(&[]string{"nope"})
	assert.Equal(t, "invalid", ctlCode(t, err))
}

// thread.pull 取哪个仓库：调用方在主仓库 → 来源的同项目仓库（来源主仓库，或来源挂载的本项目）；调用方在关联仓库 → 来源主仓库
// （来源就是该项目）或来源的同项目关联仓库（须就绪）；来源没有该项目的检出（不论带不带 mount）、调用方没有这个挂载 → invalid_params。
func TestOnThreadPullMount(t *testing.T) {
	le := newLinkedEnv(t)
	x := le.newOrb()
	caller := le.threadOn(x, "", le.main, "")
	le.mount(x, le.core, "core", "ready")
	sameProject := le.threadOn(le.newOrb(), "", le.main, "")
	coreThread := le.threadOn(le.newOrb(), "", le.core, "")
	y := le.newOrb()
	mainWithCore := le.threadOn(y, "", le.main, "")
	le.mount(y, le.core, "core-src", "ready")
	z := le.newOrb()
	mainPendingCore := le.threadOn(z, "", le.main, "")
	le.mount(z, le.core, "core", "pending")
	w := le.newOrb()
	coreWithMain := le.threadOn(w, "", le.core, "")
	le.mount(w, le.main, "app", "ready")

	m := newFSMachines()
	var prepared apigen.OrbSyncPrepareRequest
	m.mux.HandleFunc("POST /sync/prepare", func(w http.ResponseWriter, r *http.Request) {
		prepared = apigen.OrbSyncPrepareRequest{}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&prepared))
		_ = json.NewEncoder(w).Encode(apigen.OrbSyncState{Root: "/home/u/repo", Head: "1111111111111111111111111111111111111111",
			Snapshot: "1111111111111111111111111111111111111111"})
	})
	le.c.SetMachines(m)
	pull := func(target string, mount *string) error {
		_, err := le.c.onThreadPull(le.ctx, x, raw(apigen.LinkCtlThreadPullParams{ThreadID: caller.ID, Target: target, BundlePath: "/home/u/b", Mount: mount}))
		return err
	}

	for name, tc := range map[string]struct {
		target string
		mount  *string
		want   *string
	}{
		"主仓库 ← 同项目来源的主仓库":         {sameProject.ID, nil, nil},
		"关联仓库 ← 该项目来源的主仓库":        {coreThread.ID, new("core"), nil},
		"关联仓库 ← 来源的同项目关联仓库":       {mainWithCore.ID, new("core"), new("core-src")},
		"主仓库 ← 来源主仓库（来源也挂了 core）": {mainWithCore.ID, nil, nil},
		"主仓库 ← 别的项目来源挂载的本项目":      {coreWithMain.ID, nil, new("app")},
	} {
		require.NoError(t, pull(tc.target, tc.mount), name)
		assert.Equal(t, tc.want, prepared.Mount, name)
	}
	assert.Equal(t, "invalid_params", ctlCode(t, pull(coreThread.ID, nil)), "不带 mount：来源没有调用方项目的检出，不把别的项目取进主仓库")
	assert.Equal(t, "invalid_params", ctlCode(t, pull(sameProject.ID, new("core"))), "来源没有 core 的检出")
	assert.Equal(t, "invalid_params", ctlCode(t, pull(mainPendingCore.ID, new("core"))), "来源的 core 还没就绪")
	assert.Equal(t, "invalid_params", ctlCode(t, pull(sameProject.ID, new("nope"))), "调用方没有这个挂载")
}

// 关联关系按挂载单向生效：main 的线程（orb 挂了 core）能列出、取 core 的线程，core 的线程看不到 main 的；全自动 orb 上的
// 线程两个方向都不适用。
func TestThreadListLinkedRelation(t *testing.T) {
	le := newLinkedEnv(t)
	x := le.newOrb()
	caller := le.threadOn(x, "", le.main, "")
	le.mount(x, le.core, "core", "ready")
	coreThread := le.threadOn(le.newOrb(), "", le.core, "")
	le.threadOn(le.newOrb(), "", le.docs, "") // 没挂载的关联项目
	auto := le.newOrb()
	le.setAutomation(auto)
	coreAuto := le.threadOn(auto, "", le.core, "")

	list := func(orb, thread string) map[string]apigen.LinkCtlThreadListItemRelation {
		out, err := le.c.onThreadList(le.ctx, orb, raw(apigen.LinkCtlThreadListParams{ThreadID: thread}))
		require.NoError(t, err)
		got := map[string]apigen.LinkCtlThreadListItemRelation{}
		for _, it := range out.(apigen.LinkCtlThreadListResult).Threads {
			got[it.ID] = it.Relation
		}
		return got
	}
	assert.Equal(t, map[string]apigen.LinkCtlThreadListItemRelation{coreThread.ID: apigen.ThreadRelationLinked}, list(x, caller.ID))
	assert.Empty(t, list(*coreThread.OrbID, coreThread.ID), "反方向不成立")

	_, err := le.c.contactTarget(le.ctx, caller, coreThread.ID)
	require.NoError(t, err, "能联系挂载的关联项目的线程")
	_, err = le.c.contactTarget(le.ctx, coreThread, caller.ID)
	assert.Equal(t, CodeForbidden, ctlCode(t, err), "联系也是单向的")
	_, err = le.c.contactTarget(le.ctx, caller, coreAuto.ID)
	assert.Equal(t, CodeForbidden, ctlCode(t, err), "全自动 orb 上的关联项目线程不能联系")
	_, err = le.c.pullSource(le.ctx, caller, coreAuto.ID)
	assert.Equal(t, CodeForbidden, ctlCode(t, err), "全自动 orb 上的关联项目线程不能取")
	_, err = le.c.pullSource(le.ctx, coreThread, caller.ID)
	assert.Equal(t, CodeForbidden, ctlCode(t, err))

	// 调用方自己在全自动 orb 上：挂了 core 也不得 linked 关系
	autoCaller := le.threadOn(auto, "", le.main, "")
	le.mount(auto, le.core, "core", "ready")
	assert.Empty(t, list(auto, autoCaller.ID))
	_, err = le.c.pullSource(le.ctx, autoCaller, coreThread.ID)
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
}
