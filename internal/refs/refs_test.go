package refs_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/artifacts"
	"github.com/Lynricsy/Oryn/internal/boxes"
	"github.com/Lynricsy/Oryn/internal/modelcat"
	"github.com/Lynricsy/Oryn/internal/refs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const (
	artA = "art_01JCZ00000000000000000000A"
	artB = "art_01JCZ00000000000000000000B"
	artD = "art_01JCZ00000000000000000000D" // 在回收站里
)

type fakeArtifacts struct {
	byID    map[string]artifacts.Artifact
	list    []artifacts.Artifact
	filters []artifacts.Filter
}

func (f *fakeArtifacts) Get(_ context.Context, id string) (artifacts.Artifact, error) {
	a, ok := f.byID[id]
	if !ok {
		return artifacts.Artifact{}, &artifacts.OpError{Code: artifacts.CodeNotFound, Message: "no " + id}
	}
	return a, nil
}

func (f *fakeArtifacts) List(_ context.Context, fl artifacts.Filter) ([]artifacts.Artifact, error) {
	f.filters = append(f.filters, fl)
	return f.list, nil
}

type fakeBoxes []apigen.Box

func (f fakeBoxes) Get(_ context.Context, ref string) (apigen.Box, error) {
	for _, b := range f {
		if b.Name == ref {
			return b, nil
		}
	}
	return apigen.Box{}, &boxes.Error{Code: boxes.CodeBoxNotFound, Message: "box " + ref + " not found"}
}

func (f fakeBoxes) List(context.Context) ([]apigen.Box, error) { return f, nil }

type fakeModels []modelcat.Model

func (f fakeModels) Get(context.Context, bool) (modelcat.Result, error) {
	return modelcat.Result{Models: f}, nil
}

type fakeThreads map[string][]refs.Related

func (f fakeThreads) RefThreads(_ context.Context, caller db.Thread) ([]refs.Related, error) {
	return f[caller.ID], nil
}

// env 是一个库与一套假的依赖：项目 prj_a（仓库 github.com/o/a）；orb 普通、全自动、不可信与 runner 各一台；
// 线程 T-main（prj_a，普通 orb）、T-other（prj_a）、T-bare（无项目）、T-untrusted（prj_a，不可信 orb）、T-auto（全自动 orb）、
// T-runner（runner orb，prj_a）。
type env struct {
	ctx  context.Context
	st   *store.Store
	cs   *secrets.ChatSecrets
	arts *fakeArtifacts
	svc  *refs.Service
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := st.DB.ExecContext(ctx, q, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO projects (id, name, repo_url, shallow_clone, created_at, updated_at) VALUES ('prj_a', 'Alpha', 'https://github.com/o/a', 0, 1, 1)`)
	exec(`INSERT INTO projects (id, name, shallow_clone, created_at, updated_at) VALUES ('prj_b', 'Beta', 0, 1, 1)`)
	exec(`INSERT INTO providers (id, name, token_hash, created_at) VALUES ('prov_t', 'local', 'h', 1)`)
	for _, o := range []struct {
		id, kind          string
		auto, untrustedOK int
	}{{"orb-plain", "orb", 0, 0}, {"orb-auto", "orb", 1, 0}, {"orb-untrusted", "orb", 0, 1}, {"orb-runner", "runner", 0, 0}} {
		exec(`INSERT INTO orbs (id, provider_id, type, cpus, memory_mb, image, state, state_changed_at, token_hash, created_at, kind, automation, untrusted)
			VALUES (?, 'prov_t', 'small', 1, 1024, 'img', 'ready', 1, ?, 1, ?, ?, ?)`, o.id, o.id, o.kind, o.auto, o.untrustedOK)
	}
	for _, th := range []struct {
		id, title, orb string
		project        any
	}{
		{"T-main", "Main work", "orb-plain", "prj_a"},
		{"T-other", "Other work", "orb-plain", "prj_a"},
		{"T-bare", "", "orb-plain", nil},
		{"T-untrusted", "From webhook", "orb-untrusted", "prj_a"},
		{"T-auto", "Auto", "orb-auto", "prj_a"},
		{"T-runner", "On laptop", "orb-runner", "prj_a"},
	} {
		exec(`INSERT INTO threads (id, project_id, orb_id, title, title_source, state, state_changed_at, session_dir, created_at, updated_at, kind)
			VALUES (?, ?, ?, ?, 'auto', 'idle', 0, '/a', 1, 1, 'work')`, th.id, th.project, th.orb, th.title)
	}
	exec(`INSERT INTO work_items (id, number, bot_id, title, status, created_by, created_at, updated_at, last_activity_at)
		VALUES ('wit_a', 7, 'bot_primary', 'Ship M51', 'working', 'bot', 1, 1, 1)`)
	arts := &fakeArtifacts{byID: map[string]artifacts.Artifact{
		artA: {ID: artA, Title: "Report", Kind: "web", Version: 3},
		artB: {ID: artB, Title: "Deck", Kind: "web", Type: "pptx", Version: 1},
		artD: {ID: artD, Title: "Old", Kind: "web", Version: 1, DeletedAt: time.UnixMilli(1)},
	}}
	svc := refs.New(refs.Config{
		Store:     st,
		Artifacts: arts,
		Boxes:     fakeBoxes{{Name: "blog", State: apigen.BoxState("running")}},
		Models:    fakeModels{{Provider: "anthropic", ID: "claude-x", Name: "Claude X"}, {Provider: "openrouter", ID: "meta/llama-4", Name: ""}},
		Threads:   fakeThreads{"T-main": {{Thread: db.Thread{ID: "T-other", Title: "Other work", State: "idle"}, Relation: "project"}}},
	})
	return &env{ctx: ctx, st: st, cs: secrets.NewChatSecrets(st, box), arts: arts, svc: svc}
}

func (e *env) thread(t *testing.T, id string) db.Thread {
	t.Helper()
	th, err := e.st.Q.GetThread(e.ctx, id)
	require.NoError(t, err)
	return th
}

func (e *env) secret(t *testing.T, c secrets.ChatCreate) string {
	t.Helper()
	m, _, err := e.cs.Create(e.ctx, c)
	require.NoError(t, err)
	return m.ID
}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want refs.Ref
		ok   bool
	}{
		{"oryn://thread/self", refs.Ref{Kind: "thread", ID: "self"}, true},
		{"oryn://thread/T-0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", refs.Ref{Kind: "thread", ID: "T-0193a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"}, true},
		{"oryn://project/current", refs.Ref{Kind: "project", ID: "current"}, true},
		{"oryn://artifact/" + artA + "?v=2", refs.Ref{Kind: "artifact", ID: artA, Version: 2}, true},
		{"oryn://secret/my-api.key", refs.Ref{Kind: "secret", ID: "my-api.key"}, true},
		{"oryn://box/blog", refs.Ref{Kind: "box", ID: "blog"}, true},
		{"oryn://item/12", refs.Ref{Kind: "item", ID: "12"}, true},
		{"oryn://model/openrouter/meta/llama-4", refs.Ref{Kind: "model", ID: "openrouter/meta/llama-4"}, true},
		// 不合法：kind 仍取出来供原样回显
		{"oryn://thread/", refs.Ref{Kind: "thread"}, false},
		{"oryn://thread/a b", refs.Ref{Kind: "thread", ID: "a b"}, false},
		{"oryn://thread/T-1?v=2", refs.Ref{Kind: "thread", Version: 2}, false},
		{"oryn://artifact/" + artA + "?v=0", refs.Ref{Kind: "artifact"}, false},
		{"oryn://artifact/" + artA + "?x=1", refs.Ref{Kind: "artifact"}, false},
		{"oryn://artifact/art_bad", refs.Ref{Kind: "artifact", ID: "art_bad"}, false},
		{"oryn://secret/Upper", refs.Ref{Kind: "secret", ID: "Upper"}, false},
		{"oryn://box/Bad--name", refs.Ref{Kind: "box", ID: "Bad--name"}, false},
		{"oryn://item/#3", refs.Ref{Kind: "item", ID: "#3"}, false},
		{"oryn://item/0", refs.Ref{Kind: "item", ID: "0"}, false},
		{"oryn://model/claude-x", refs.Ref{Kind: "model", ID: "claude-x"}, false},
		{"oryn://model/anthropic//x", refs.Ref{Kind: "model", ID: "anthropic//x"}, false},
		{"oryn://model/anthropic/x y", refs.Ref{Kind: "model", ID: "anthropic/x y"}, false},
		{"oryn://library/f", refs.Ref{Kind: "library", ID: "f"}, false},
		{"oryn://thread", refs.Ref{Kind: "thread"}, false},
		{"https://x.test/thread/self", refs.Ref{}, false},
	} {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := refs.Parse(tc.in)
			assert.Equal(t, tc.ok, ok, "Parse(%q) ok", tc.in)
			if tc.ok {
				assert.Equal(t, tc.want, got, "Parse(%q)", tc.in)
			} else {
				assert.Equal(t, tc.want.Kind, got.Kind, "Parse(%q) kind", tc.in)
			}
		})
	}
}

// okRef 是 status=ok 的期望（只比较给出的字段）。
func okRef(t *testing.T, got apigen.ThreadRef, id, title, detail, state, href string) {
	t.Helper()
	require.Equal(t, apigen.ThreadRefOk, got.Status, "%s", got.Ref)
	assert.Equal(t, id, deref(got.ID), "%s id", got.Ref)
	assert.Equal(t, title, deref(got.Title), "%s title", got.Ref)
	assert.Equal(t, detail, deref(got.Detail), "%s detail", got.Ref)
	assert.Equal(t, state, deref(got.State), "%s state", got.Ref)
	assert.Equal(t, href, deref(got.Href), "%s href", got.Ref)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// 各 kind 存在即 ok（别名按视角线程展开）；不合法、不存在、回收站里、版本不存在的统一 unavailable，结果与请求按位置对应。
func TestResolve(t *testing.T) {
	e := newEnv(t)
	in := []string{
		"oryn://thread/self",
		"oryn://thread/T-other",
		"oryn://thread/T-missing",
		"oryn://project/current",
		"oryn://project/prj_b",
		"oryn://project/prj_missing",
		"oryn://artifact/" + artA,
		"oryn://artifact/" + artA + "?v=2",
		"oryn://artifact/" + artA + "?v=4",
		"oryn://artifact/" + artB,
		"oryn://artifact/" + artD,
		"oryn://artifact/art_01JCZ00000000000000000000Z",
		"oryn://box/blog",
		"oryn://box/nope",
		"oryn://item/7",
		"oryn://item/8",
		"oryn://model/anthropic/claude-x",
		"oryn://model/openrouter/meta/llama-4",
		"oryn://model/anthropic/claude-y",
		"oryn://weird/x",
		"not a ref",
		"oryn://thread/self",
	}
	out, err := e.svc.Resolve(e.ctx, "T-main", in)
	require.NoError(t, err)
	require.Len(t, out, len(in))
	for i, r := range out {
		assert.Equal(t, in[i], r.Ref, "按位置对应")
	}
	okRef(t, out[0], "T-main", "Main work", "", "idle", "/t/T-main")
	okRef(t, out[1], "T-other", "Other work", "", "idle", "/t/T-other")
	okRef(t, out[3], "prj_a", "Alpha", "https://github.com/o/a", "", "/projects/prj_a")
	okRef(t, out[4], "prj_b", "Beta", "", "", "/projects/prj_b")
	okRef(t, out[6], artA, "Report", "web · v3", "", "/artifacts/"+artA)
	assert.Equal(t, 3, *out[6].Version)
	okRef(t, out[7], artA, "Report", "web · v2", "", "/artifacts/"+artA)
	assert.Equal(t, 2, *out[7].Version)
	okRef(t, out[9], artB, "Deck", "pptx · v1", "", "/artifacts/"+artB)
	okRef(t, out[12], "blog", "blog", "running", "running", "/boxes/blog")
	okRef(t, out[14], "7", "Ship M51", "", "working", "/items/7")
	okRef(t, out[16], "anthropic/claude-x", "Claude X", "anthropic", "", "")
	okRef(t, out[17], "openrouter/meta/llama-4", "meta/llama-4", "openrouter", "", "")
	assert.Equal(t, out[0], out[21], "重复的引用结果相同")
	for _, i := range []int{2, 5, 8, 10, 11, 13, 15, 18, 19, 20} {
		assert.Equal(t, apigen.ThreadRefUnavailable, out[i].Status, in[i])
		assert.Nil(t, out[i].ID, in[i])
		assert.Nil(t, out[i].Title, in[i])
	}
	assert.Equal(t, "weird", out[19].Kind, "不认得的 kind 原样返回")
	assert.Equal(t, "", out[20].Kind)

	// 没有项目的线程：project/current 不可用；视角线程不存在 → ErrThreadNotFound
	out, err = e.svc.Resolve(e.ctx, "T-bare", []string{"oryn://project/current", "oryn://thread/self"})
	require.NoError(t, err)
	assert.Equal(t, apigen.ThreadRefUnavailable, out[0].Status)
	okRef(t, out[1], "T-bare", "T-bare", "", "idle", "/t/T-bare")
	_, err = e.svc.Resolve(e.ctx, "T-missing", []string{"oryn://thread/self"})
	assert.ErrorIs(t, err, refs.ErrThreadNotFound)

	// 依赖没配置时对应的 kind 一律 unavailable
	bare := refs.New(refs.Config{Store: e.st})
	out, err = bare.Resolve(e.ctx, "T-main", []string{"oryn://artifact/" + artA, "oryn://box/blog", "oryn://model/anthropic/claude-x"})
	require.NoError(t, err)
	for _, r := range out {
		assert.Equal(t, apigen.ThreadRefUnavailable, r.Status, r.Ref)
	}
}

// 密钥沿用注册时的解析：本线程的线程级 → 本项目 → 全局；别的线程的、未绑定的与别的项目的不可见；不可信线程只认在它里面
// 粘贴的；结果只有名字与作用域，没有值。
func TestResolveSecrets(t *testing.T) {
	e := newEnv(t)
	e.secret(t, secrets.ChatCreate{Value: "global-v", Scope: "global", Name: "api-key", Label: "Global key"})
	e.secret(t, secrets.ChatCreate{Value: "project-v", Scope: "project", Name: "api-key", ProjectID: "prj_a", Label: "Alpha key"})
	e.secret(t, secrets.ChatCreate{Value: "only-global", Scope: "global", Name: "solo"})
	e.secret(t, secrets.ChatCreate{Value: "beta-v", Scope: "project", Name: "beta-only", ProjectID: "prj_b"})
	mine := e.secret(t, secrets.ChatCreate{Value: "pasted-main", ThreadID: "T-main", Label: "Pasted here"})
	theirs := e.secret(t, secrets.ChatCreate{Value: "pasted-other", ThreadID: "T-other"})
	unbound := e.secret(t, secrets.ChatCreate{Value: "unbound-v"})
	untrustedOwn := e.secret(t, secrets.ChatCreate{Value: "pasted-untrusted", ThreadID: "T-untrusted"})

	ask := []string{"oryn://secret/api-key", "oryn://secret/solo", "oryn://secret/" + mine, "oryn://secret/" + theirs,
		"oryn://secret/" + unbound, "oryn://secret/beta-only", "oryn://secret/" + untrustedOwn}
	out, err := e.svc.Resolve(e.ctx, "T-main", ask)
	require.NoError(t, err)
	okRef(t, out[0], "api-key", "Alpha key", "project", "", "")
	okRef(t, out[1], "solo", "solo", "global", "", "")
	okRef(t, out[2], mine, "Pasted here", "thread", "", "")
	for _, i := range []int{3, 4, 5, 6} {
		assert.Equal(t, apigen.ThreadRefUnavailable, out[i].Status, ask[i])
	}

	// 没有项目的线程：同 id 回落到全局
	out, err = e.svc.Resolve(e.ctx, "T-bare", ask[:1])
	require.NoError(t, err)
	okRef(t, out[0], "api-key", "Global key", "global", "", "")

	// 不可信线程：命名密钥一律不可见，只有在它里面粘贴的
	out, err = e.svc.Resolve(e.ctx, "T-untrusted", ask)
	require.NoError(t, err)
	for i, r := range out {
		if i == 6 {
			okRef(t, r, untrustedOwn, untrustedOwn, "thread", "", "")
			continue
		}
		assert.Equal(t, apigen.ThreadRefUnavailable, r.Status, ask[i])
	}
	// threads.untrusted 本身（orb 可信）也算
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET untrusted = 1 WHERE id = 'T-main'`)
	require.NoError(t, err)
	out, err = e.svc.Resolve(e.ctx, "T-main", ask[:3])
	require.NoError(t, err)
	assert.Equal(t, apigen.ThreadRefUnavailable, out[0].Status)
	assert.Equal(t, apigen.ThreadRefUnavailable, out[1].Status)
	assert.Equal(t, apigen.ThreadRefOk, out[2].Status, "在它里面粘贴的仍可见")
}

func listRefs(t *testing.T, e *env, thread, kind string) []apigen.LinkCtlRefItem {
	t.Helper()
	items, err := e.svc.List(e.ctx, e.thread(t, thread), kind)
	require.NoError(t, err)
	return items
}

func refsOf(items []apigen.LinkCtlRefItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Ref
	}
	return out
}

// List 各类的范围：线程是自己加 thread.list 能看到的；项目是所属的；artifact 同 list_artifacts（Runner 与没有项目的线程
// 只看自己的）；box 全自动 orb 上为空；模型来自目录；不认得的 kind 报错；全部列出按固定顺序。
func TestList(t *testing.T) {
	e := newEnv(t)
	e.arts.list = []artifacts.Artifact{e.arts.byID[artA], e.arts.byID[artB]}

	threads := listRefs(t, e, "T-main", "thread")
	assert.Equal(t, []string{"oryn://thread/T-main", "oryn://thread/T-other"}, refsOf(threads))
	assert.Equal(t, "Main work", threads[0].Title)
	assert.Equal(t, "this thread", deref(threads[0].Detail))
	assert.Equal(t, "project · idle", deref(threads[1].Detail))

	projects := listRefs(t, e, "T-main", "project")
	require.Len(t, projects, 1)
	assert.Equal(t, apigen.LinkCtlRefItem{Ref: "oryn://project/prj_a", Kind: "project", Title: "Alpha", Detail: new("https://github.com/o/a")}, projects[0])
	assert.Empty(t, listRefs(t, e, "T-bare", "project"))
	// M53：线程 orb 上挂载的关联项目排在线程的项目之后；没有项目的线程也列出它 orb 上的挂载
	_, err := e.st.Q.InsertOrbRepo(e.ctx, db.InsertOrbRepoParams{OrbID: "orb-plain", ProjectID: "prj_b", MountName: "beta", CreatedAt: 1})
	require.NoError(t, err)
	linked := apigen.LinkCtlRefItem{Ref: "oryn://project/prj_b", Kind: "project", Title: "Beta", Detail: new("linked · ~/workspace/linked/beta")}
	assert.Equal(t, []apigen.LinkCtlRefItem{projects[0], linked}, listRefs(t, e, "T-main", "project"))
	assert.Equal(t, []apigen.LinkCtlRefItem{linked}, listRefs(t, e, "T-bare", "project"))
	_, err = e.st.DB.ExecContext(e.ctx, `DELETE FROM orb_repos`)
	require.NoError(t, err)

	arts := listRefs(t, e, "T-main", "artifact")
	assert.Equal(t, []string{"oryn://artifact/" + artA, "oryn://artifact/" + artB}, refsOf(arts))
	assert.Equal(t, "pptx · v1", deref(arts[1].Detail))
	listRefs(t, e, "T-bare", "artifact")
	listRefs(t, e, "T-runner", "artifact")
	assert.Equal(t, []artifacts.Filter{{ProjectID: "prj_a"}, {ThreadID: "T-bare"}, {ThreadID: "T-runner"}}, e.arts.filters,
		"有项目的看同项目的；没有项目的与 Runner 上的只看自己的")

	assert.Equal(t, []string{"oryn://box/blog"}, refsOf(listRefs(t, e, "T-main", "box")))
	assert.Empty(t, listRefs(t, e, "T-auto", "box"), "全自动 orb 不能用 box")

	models := listRefs(t, e, "T-main", "model")
	assert.Equal(t, []string{"oryn://model/anthropic/claude-x", "oryn://model/openrouter/meta/llama-4"}, refsOf(models))
	assert.Equal(t, "Claude X", models[0].Title)
	assert.Equal(t, "anthropic", deref(models[0].Detail))

	for _, k := range []string{"item", "weird"} {
		_, err := e.svc.List(e.ctx, e.thread(t, "T-main"), k)
		assert.ErrorIs(t, err, refs.ErrUnknownKind, k)
	}

	var kinds []string
	for _, it := range listRefs(t, e, "T-main", "") {
		if len(kinds) == 0 || kinds[len(kinds)-1] != it.Kind {
			kinds = append(kinds, it.Kind)
		}
	}
	assert.Equal(t, []string{"thread", "project", "artifact", "box", "model"}, kinds, "全部列出按 ListKinds 的顺序（没有密钥）")

	// 每类至多 MaxItems 项
	e.arts.list = nil
	for i := range refs.MaxItems + 20 {
		e.arts.list = append(e.arts.list, artifacts.Artifact{ID: fmt.Sprintf("art_%026d", i), Title: "x", Kind: "web", Version: 1})
	}
	assert.Len(t, listRefs(t, e, "T-main", "artifact"), refs.MaxItems)
}

// secret 类：可信线程列本线程的线程级与能解析到的命名密钥（同 id 取优先级最高的那行），不可信线程只列在它里面粘贴的；
// 只有 id、名字与作用域。
func TestListSecrets(t *testing.T) {
	e := newEnv(t)
	e.secret(t, secrets.ChatCreate{Value: "global-v", Scope: "global", Name: "api-key", Label: "Global key"})
	e.secret(t, secrets.ChatCreate{Value: "project-v", Scope: "project", Name: "api-key", ProjectID: "prj_a", Label: "Alpha key"})
	e.secret(t, secrets.ChatCreate{Value: "beta-v", Scope: "project", Name: "beta-only", ProjectID: "prj_b"})
	mine := e.secret(t, secrets.ChatCreate{Value: "pasted-main", ThreadID: "T-main"})
	e.secret(t, secrets.ChatCreate{Value: "pasted-other", ThreadID: "T-other"})
	e.secret(t, secrets.ChatCreate{Value: "unbound-v"})
	untrustedOwn := e.secret(t, secrets.ChatCreate{Value: "pasted-untrusted", ThreadID: "T-untrusted", Label: "From owner"})

	got := listRefs(t, e, "T-main", "secret")
	byRef := map[string]apigen.LinkCtlRefItem{}
	for _, it := range got {
		byRef[it.Ref] = it
	}
	assert.Len(t, got, 2)
	assert.Equal(t, apigen.LinkCtlRefItem{Ref: "oryn://secret/api-key", Kind: "secret", Title: "Alpha key", Detail: new("project")}, byRef["oryn://secret/api-key"])
	assert.Equal(t, apigen.LinkCtlRefItem{Ref: "oryn://secret/" + mine, Kind: "secret", Title: mine, Detail: new("thread")}, byRef["oryn://secret/"+mine])

	got = listRefs(t, e, "T-untrusted", "secret")
	assert.Equal(t, []apigen.LinkCtlRefItem{{Ref: "oryn://secret/" + untrustedOwn, Kind: "secret", Title: "From owner", Detail: new("thread")}}, got)
	for _, it := range listRefs(t, e, "T-untrusted", "") {
		assert.False(t, it.Kind == "secret" && !strings.HasSuffix(it.Ref, untrustedOwn), "不可信线程全部列出时也只有粘贴的密钥：%s", it.Ref)
	}
}
