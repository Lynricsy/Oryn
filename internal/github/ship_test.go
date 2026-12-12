package github

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// hostedProject 建一个基线为 main 的托管项目。
func (e *testEnv) hostedProject() string {
	e.t.Helper()
	p := e.project("")
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE projects SET hosted = 1, base_branch = 'main' WHERE id = ?`, p)
	require.NoError(e.t, err)
	return p
}

// pushed 记一条线程推到 projectID 的 ref 的推送（同 afterHostedPush 写的 repo_pushes）。
func (e *testEnv) pushed(projectID, threadID, ref string) {
	e.t.Helper()
	require.NoError(e.t, e.st.Q.InsertRepoPush(e.ctx, db.InsertRepoPushParams{
		ProjectID: projectID, ThreadID: threadID, OrbID: "orb-1", Ref: ref, OldSha: shaA, NewSha: shaB, PushedAt: 1,
	}))
}

// M53：线程在主仓库与关联仓库各开 PR 时，全部了结（没有打开的关联 PR）且至少一个已合并才算已交付；关闭未合并的不计，
// 但关闭会让余下已合并的那个生效。
func TestShipAfterAllPulls(t *testing.T) {
	e := newEnv(t)
	p := e.boundProject()
	close := func(n int64, mergedAt string) {
		e.deliver("pull_request", prEvent("closed", n, shaA, 0, func(pr map[string]any) {
			pr["state"] = "closed"
			if mergedAt != "" {
				pr["merged"], pr["merged_at"] = true, mergedAt
			}
		}))
	}

	// 两个 PR 先后合并：第二个合并时才交付，时间取它的合并时间
	th := e.workThread(p)
	e.linkPull(th, 12)
	e.linkPull(th, 13)
	close(12, "2026-11-16T09:00:00Z")
	_, shipped := e.shippedAt(th)
	assert.False(t, shipped, "还有打开的 PR")
	close(13, "2026-11-16T10:00:00Z")
	at, shipped := e.shippedAt(th)
	require.True(t, shipped)
	assert.Equal(t, githubTimeMs("2026-11-16T10:00:00Z"), at)

	// 一个合并、另一个随后关闭未合并：关闭时交付
	th2 := e.workThread(p)
	e.linkPull(th2, 14)
	e.linkPull(th2, 15)
	close(14, "2026-11-16T09:00:00Z")
	_, shipped = e.shippedAt(th2)
	assert.False(t, shipped)
	close(15, "")
	at, shipped = e.shippedAt(th2)
	require.True(t, shipped)
	assert.Equal(t, e.clock.Now().UnixMilli(), at)

	// 都关闭未合并：不交付
	th3 := e.workThread(p)
	e.linkPull(th3, 16)
	e.linkPull(th3, 17)
	close(16, "")
	close(17, "")
	_, shipped = e.shippedAt(th3)
	assert.False(t, shipped)
}

// M53：托管主项目推基线时还有打开的关联 PR 不交付，PR 合并后交付；推关联的托管项目的基线、推别的分支都不算。
func TestShipIfCompleteHostedBase(t *testing.T) {
	e := newEnv(t)
	e.boundProject()
	h := e.hostedProject()
	th := e.workThread(h)
	e.linkPull(th, 12)
	e.pushed(h, th, "refs/heads/main")
	require.NoError(t, e.s.ShipIfComplete(e.ctx, th, 100))
	_, shipped := e.shippedAt(th)
	assert.False(t, shipped, "还有打开的 PR")
	e.deliver("pull_request", prEvent("closed", 12, shaA, 0, func(pr map[string]any) {
		pr["state"], pr["merged"], pr["merged_at"] = "closed", true, "2026-11-16T09:00:00Z"
	}))
	_, shipped = e.shippedAt(th)
	assert.True(t, shipped)

	linked := e.hostedProject()
	th2 := e.workThread(h)
	e.pushed(linked, th2, "refs/heads/main")
	e.pushed(h, th2, "refs/heads/feat")
	require.NoError(t, e.s.ShipIfComplete(e.ctx, th2, 100))
	_, shipped = e.shippedAt(th2)
	assert.False(t, shipped, "推关联项目的基线与主项目的别的分支不算交付")
	e.pushed(h, th2, "refs/heads/main")
	require.NoError(t, e.s.ShipIfComplete(e.ctx, th2, 100))
	at, shipped := e.shippedAt(th2)
	require.True(t, shipped)
	assert.EqualValues(t, 100, at)

	// 非托管主项目推基线不算（交付靠 PR 合并）
	plain := e.project("https://gitlab.com/team/app")
	_, err := e.st.DB.ExecContext(e.ctx, `UPDATE projects SET base_branch = 'main' WHERE id = ?`, plain)
	require.NoError(t, err)
	th3 := e.workThread(plain)
	e.pushed(plain, th3, "refs/heads/main")
	require.NoError(t, e.s.ShipIfComplete(e.ctx, th3, 100))
	_, shipped = e.shippedAt(th3)
	assert.False(t, shipped)
}

// M53：prepare 记录按写往的仓库所属项目的门禁哈希核对；github_gates 按挂载名取关联项目的门禁。
func TestPreparedLinkedRepo(t *testing.T) {
	e := newEnv(t)
	prj := e.project("https://github.com/acme/widgets")
	core := e.project("https://github.com/Acme/Core.git")
	raw, err := orbs.EncodeGitHubGates([]byte(`{"push":true,"pr":false}`))
	require.NoError(t, err)
	require.NoError(t, e.st.Q.SetProjectGithubGates(e.ctx, db.SetProjectGithubGatesParams{GithubGates: raw, UpdatedAt: 2, ID: core}))
	o := e.orb(prj, "", "").ID
	_, err = e.st.Q.InsertOrbRepo(e.ctx, db.InsertOrbRepoParams{OrbID: o, ProjectID: core, MountName: "core", CreatedAt: 1})
	require.NoError(t, err)

	coreHash := orbs.GitHubGatesHash(raw)
	sha := "0123456789abcdef0123456789abcdef01234567"
	require.NoError(t, e.s.PrepareReport(e.ctx, o, apigen.LinkCtlGithubPrepareReportParams{
		ThreadID: "T-1", Sha: sha, Level: "push", GatesHash: coreHash,
	}))
	assert.Equal(t, egress.PreparePassed, e.s.Prepared(e.ctx, o, "acme/core", sha, "push"))
	assert.Equal(t, egress.PrepareStale, e.s.Prepared(e.ctx, o, "acme/widgets", sha, "push"), "主仓库按主项目门禁哈希")
	assert.Equal(t, egress.PrepareStale, e.s.Prepared(e.ctx, o, "", sha, "push"), "仓库未知按主项目")
	assert.Equal(t, egress.PrepareStale, e.s.Prepared(e.ctx, o, "acme/other", sha, "push"), "没挂载的仓库按主项目")

	hashOf := func(params map[string]any) (string, error) {
		res, err := e.s.toolGates(e.ctx, o, params)
		if err != nil {
			return "", err
		}
		return res.Details["gatesHash"].(string), nil
	}
	h, err := hashOf(map[string]any{"mount": "core"})
	require.NoError(t, err)
	assert.Equal(t, coreHash, h)
	h, err = hashOf(map[string]any{})
	require.NoError(t, err)
	assert.Equal(t, orbs.GitHubGatesHash(nil), h)
	_, err = hashOf(map[string]any{"mount": "nope"})
	assert.Equal(t, codeInvalidParams, codeOf(err))
}
