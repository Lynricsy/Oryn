package orbs

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M53：已挂载的 GitHub 关联仓库在出站策略里各带关联项目的门禁（没开门禁的值为 nil）；非 GitHub 与已归档的不进；
// 没有这类挂载时 RepoGates 为 nil。
func TestPlanLinkedRepoGates(t *testing.T) {
	ctx := context.Background()
	l := newLinkedStore(t)
	main := l.project("main", repoURL("https://github.com/acme/app"))
	l.exec(`UPDATE projects SET github_gates = '{"push":true}' WHERE id = ?`, main)
	gated := l.project("core", repoURL("https://github.com/Acme/Core.git"))
	l.exec(`UPDATE projects SET github_gates = '{"pr":true,"prHeadings":["Summary"]}' WHERE id = ?`, gated)
	open := l.project("lib", repoURL("https://github.com/acme/lib"))
	gitlab := l.project("gl", repoURL("https://gitlab.com/team/gl"))
	old := l.project("old", repoURL("https://github.com/acme/old"))
	l.exec(`UPDATE projects SET archived_at = 5, github_gates = '{"push":true}' WHERE id = ?`, old)

	o := l.orb(main)
	for name, prj := range map[string]string{"core": gated, "lib": open, "gl": gitlab, "old": old} {
		l.mount(o, prj, name)
	}
	gh := stubGitHub{ok: true, gs: GitHubSetup{Login: "oryn-bot", APIOrigin: "https://api.github.com", GitOrigin: "https://github.com"}}
	d := &DefaultSetup{Store: l.st, GitHub: gh}
	p, err := d.Plan(ctx, db.Orb{ID: o, ProjectID: &main})
	require.NoError(t, err)
	require.NotNil(t, p.Egress.GitHub)
	assert.Equal(t, &egress.GateConfig{Push: true}, p.Egress.GitHub.Gates)
	assert.Equal(t, map[string]*egress.GateConfig{
		"acme/core": {PR: true, PRHeadings: []string{"Summary"}},
		"acme/lib":  nil,
	}, p.Egress.GitHub.RepoGates)

	plain := l.orb(main)
	l.mount(plain, gitlab, "gl")
	p, err = d.Plan(ctx, db.Orb{ID: plain, ProjectID: &main})
	require.NoError(t, err)
	assert.Nil(t, p.Egress.GitHub.RepoGates, "没有 GitHub 关联仓库时与改动前相同")
}

// pushRec 记录 PushSink 收到的推送。
type pushRec struct{ got []PushedRefs }

func (p *pushRec) GitPushed(_ context.Context, r PushedRefs) { p.got = append(p.got, r) }

// M53：推送记录按被推的仓库归属：主仓库与没挂载的仓库记到主项目，已挂载的关联仓库记到关联项目。
func TestGitPushedLinkedProject(t *testing.T) {
	l := newLinkedStore(t)
	app := l.project("app", repoURL("https://github.com/acme/app"))
	core := l.project("core", repoURL("https://github.com/Acme/Core.git"))
	o := l.orb(app)
	l.mount(o, core, "core")
	require.NoError(t, l.st.Q.CreateThread(context.Background(), db.CreateThreadParams{Kind: "work", ID: "thr_1", OrbID: &o, ProjectID: &app,
		Title: "t", TitleSource: "user", State: "idle", SessionDir: "/s", CreatedAt: 1, UpdatedAt: 1}))
	rec := &pushRec{}
	s := &Service{st: l.st}
	s.SetPushSink(rec)
	r := egressResolver{s: s, orbID: o}
	for _, repo := range []string{"acme/core", "acme/app", "acme/other"} {
		r.GitPushed(egress.GitPush{Host: "github.com", Repo: repo, Refs: []egress.RefUpdate{{Ref: "refs/heads/feat"}}})
	}
	require.Len(t, rec.got, 3)
	assert.Equal(t, core, rec.got[0].ProjectID)
	assert.Equal(t, app, rec.got[1].ProjectID)
	assert.Equal(t, app, rec.got[2].ProjectID)
	assert.Equal(t, "thr_1", rec.got[0].ThreadID)
}
