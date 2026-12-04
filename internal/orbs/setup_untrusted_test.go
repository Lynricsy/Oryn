package orbs

// M38 第 3a 节：不可信 orb 的凭据边界——setup 计划按项目白名单过滤主人凭据；不认领预热池、不选用也不发布项目快照；
// 快照派生沿用来源的不可信标记。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func setAllow(t *testing.T, ctx context.Context, q *db.Queries, prj string, list []UntrustedCredential) {
	t.Helper()
	raw, err := EncodeUntrustedCredentials(list)
	require.NoError(t, err)
	require.NoError(t, q.SetProjectUntrustedCredentials(ctx, db.SetProjectUntrustedCredentialsParams{UntrustedCredentials: raw, UpdatedAt: 2, ID: prj}))
}

// 项目配了全局 env 密钥 G、项目环境变量 P、项目 Git 主机 git.example.com 的令牌：不可信 orb 的 setup 参数里都没有，
// 托管仓库路由仍在；把 G 与 git.example.com 加进白名单后两者出现、P 仍不出现。可信 orb 的结果不受白名单影响。
func TestPlanUntrustedCredentials(t *testing.T) {
	ctx := context.Background()
	st, v, a, _ := projectSecretsEnv(t)
	_, err := v.Put(ctx, "G", "env", "global-secret", nil)
	require.NoError(t, err)
	px, err := v.Put(ctx, "PX", "proxy", "proxy-secret", []string{"api.example.com"})
	require.NoError(t, err)
	_, err = v.PutProject(ctx, a, "P", "env", "project-secret", true)
	require.NoError(t, err)
	_, err = v.PutProject(ctx, a, "git/git.example.com/token", "proxy", "git-secret", true)
	require.NoError(t, err)
	_, err = st.DB.ExecContext(ctx, `UPDATE projects SET hosted = 1, base_branch = 'main' WHERE id = ?`, a)
	require.NoError(t, err)
	d := &DefaultSetup{Store: st, Vault: v, PublicURL: "https://oryn.example.com"}
	plan := func(untrusted bool) SetupPlan {
		t.Helper()
		p, err := d.Plan(ctx, db.Orb{ID: "orb-" + ids.New("x"), ProjectID: &a, Untrusted: untrusted})
		require.NoError(t, err)
		return p
	}
	hosted := "oryn.example.com/git/" + a + ".git"

	trusted := plan(false)
	assert.Equal(t, "global-secret", trusted.Params.Env["G"])
	assert.Equal(t, "project-secret", trusted.Params.Env["P"])
	assert.Contains(t, trusted.Params.GitHosts, "git.example.com")
	assert.False(t, trusted.Egress.Untrusted)

	u := plan(true)
	assert.NotContains(t, u.Params.Env, "G")
	assert.NotContains(t, u.Params.Env, "P")
	assert.NotContains(t, u.Params.GitHosts, "git.example.com")
	assert.Contains(t, u.Params.GitHosts, hosted, "托管仓库路由照常（不带令牌）")
	assert.NotNil(t, u.Egress.HostedGit)
	assert.True(t, u.Egress.Untrusted)
	assert.Equal(t, egress.UntrustedAllow{}, u.Egress.Allow)

	setAllow(t, ctx, st.Q, a, []UntrustedCredential{
		{Kind: UntrustedEnv, Name: "G"}, {Kind: UntrustedGitHost, Name: "Git.Example.com"},
		{Kind: UntrustedProxySecret, Name: "PX"}, {Kind: UntrustedMemory},
	})
	u = plan(true)
	assert.Equal(t, "global-secret", u.Params.Env["G"])
	assert.NotContains(t, u.Params.Env, "P", "项目环境变量要单独允许")
	assert.Contains(t, u.Params.GitHosts, "git.example.com")
	assert.Equal(t, egress.UntrustedAllow{SecretIDs: []string{px.ID}, GitHosts: []string{"git.example.com"}, Memory: true}, u.Egress.Allow)

	again := plan(false)
	trusted.Egress, again.Egress = egress.Policy{}, egress.Policy{}
	assert.Equal(t, trusted, again, "白名单不影响可信 orb")
}

// 白名单的规整与校验；解析失败按空白名单处理。
func TestUntrustedCredentialsEncode(t *testing.T) {
	raw, err := EncodeUntrustedCredentials([]UntrustedCredential{
		{Kind: UntrustedMemory, Name: "x"}, {Kind: UntrustedEnv, Name: " B "}, {Kind: UntrustedEnv, Name: "B"}, {Kind: UntrustedGitHost, Name: "GIT.example.com"},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `[{"kind":"env","name":"B"},{"kind":"git_host","name":"git.example.com"},{"kind":"memory","name":""}]`, raw)
	for _, bad := range [][]UntrustedCredential{{{Kind: "ssh", Name: "x"}}, {{Kind: UntrustedEnv, Name: " "}}, {{Kind: UntrustedMCP, Name: "a\nb"}}} {
		_, err := EncodeUntrustedCredentials(bad)
		assert.Error(t, err, "%v", bad)
	}
	assert.Empty(t, ParseUntrustedCredentials("not json"))
	assert.Equal(t, []UntrustedCredential{{Kind: UntrustedEnv, Name: "B"}}, ParseUntrustedCredentials(`[{"kind":"env","name":"B"}]`))

	env, hosts := filterUntrusted(ParseUntrustedCredentials(raw), UntrustedEnv, map[string]string{"A": "1", "B": "2"}, []string{"Git.Example.com", "gitlab.com"})
	assert.Equal(t, map[string]string{"B": "2"}, env)
	assert.Equal(t, []string{"Git.Example.com"}, hosts)
}

// mcp.json 只保留白名单里的服务器；解析不了的整个不下发；其它文件原样。
func TestFilterUntrustedMCP(t *testing.T) {
	enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	files := []apigen.LinkCtlOmpHomeFile{
		{Path: "AGENTS.md", ContentB64: enc("hi")},
		{Path: agentcfg.MCPFile, ContentB64: enc(`{"mcpServers":{"a":{"url":"https://a"},"b":{"headers":{"Authorization":"Bearer real"}}},"x":1}`)},
	}
	out := filterUntrustedMCP(files, []UntrustedCredential{{Kind: UntrustedMCP, Name: "a"}})
	require.Len(t, out, 2)
	assert.Equal(t, files[0], out[0])
	raw, err := base64.StdEncoding.DecodeString(out[1].ContentB64)
	require.NoError(t, err)
	var doc map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &doc))
	assert.JSONEq(t, `{"a":{"url":"https://a"}}`, string(doc["mcpServers"]))
	assert.JSONEq(t, `1`, string(doc["x"]))
	assert.NotContains(t, string(raw), "Bearer real")

	out = filterUntrustedMCP([]apigen.LinkCtlOmpHomeFile{{Path: agentcfg.MCPFile, ContentB64: enc("{broken")}}, nil)
	assert.Empty(t, out, "解析不了：失败关闭，不下发")
}

// 不可信 orb 不认领预热池（池 orb 仍在池里）；不能建成池 orb 或构建 orb。
func TestPoolUntrustedNotClaimed(t *testing.T) {
	e := newPoolEnv(t, nil)
	ctx := context.Background()
	prj := e.warmProject("app", 1, nil)
	p := e.warmOne(prj)
	_, ok := e.svc.ClaimPool(ctx, CreateParams{ProjectID: prj, Untrusted: true})
	assert.False(t, ok)
	assert.Equal(t, PoolIdle, derefStr(mustOrb(t, e, p.ID).PoolState), "池 orb 仍在池里")
	_, err := e.svc.Create(ctx, CreateParams{ProjectID: prj, Pool: true, Untrusted: true})
	assert.ErrorIs(t, err, ErrInvalidState)
	_, err = e.svc.Create(ctx, CreateParams{ProjectID: prj, Prebuild: true, Untrusted: true})
	assert.ErrorIs(t, err, ErrInvalidState)
	_, ok = e.svc.ClaimPool(ctx, CreateParams{ProjectID: prj})
	assert.True(t, ok, "可信线程照常认领")
}

// 不可信 orb 不选用就绪的项目快照（也不因选用而退役它、不登记使用），到 ready 后不发布快照、mayPublish 为假；
// 可信 orb 照常命中。
func TestProjectSnapshotUntrusted(t *testing.T) {
	e := newM11Env(t, []string{FeatureRepoUpdate}, true, nil)
	ctx := context.Background()
	prj := e.project("app", nil)
	a := e.createReady(CreateParams{ProjectID: prj})
	rows := e.snapshots(prj)
	require.Len(t, rows, 1)
	s1 := rows[0]
	ops := e.drv.countOps("snapshot")

	u := e.createReady(CreateParams{ProjectID: prj, Untrusted: true})
	assert.True(t, u.Untrusted)
	assert.Nil(t, e.createSpawn(u.ID).SnapshotID, "从基础镜像起")
	assert.Nil(t, u.SnapshotOf)
	assert.False(t, e.svc.mayPublish(ctx, u, derefStr(u.ConfigHash)))
	assert.Equal(t, ops, e.drv.countOps("snapshot"), "不可信 orb 不拍快照")
	got := e.snapshot(s1.ID)
	assert.Equal(t, SnapshotReady, got.State, "就绪快照不被退役")
	assert.Zero(t, got.UseCount, "不登记使用")
	require.Len(t, e.snapshots(prj), 1)

	b := e.createReady(CreateParams{ProjectID: prj})
	assert.Equal(t, s1.ID, derefStr(b.SnapshotOf), "可信 orb 照常命中")
	assert.True(t, e.svc.mayPublish(ctx, a, derefStr(a.ConfigHash)), "可信 orb 的发布资格不变")
}

// 不可信 orb 不触发预构建对账；可信 orb 没命中快照时照常触发。
func TestPrebuildKickSkipsUntrusted(t *testing.T) {
	e := newPoolEnv(t, func(c *Config) { c.Snapshots.Prebuild.Enabled = true })
	ctx := context.Background()
	prj := e.project("app", nil)
	drain := func() int {
		n := 0
		for {
			select {
			case <-e.svc.prebuildKick:
				n++
			default:
				return n
			}
		}
	}
	drain()
	_, err := e.svc.Create(ctx, CreateParams{ProjectID: prj, Untrusted: true})
	require.NoError(t, err)
	assert.Zero(t, drain())
	_, err = e.svc.Create(ctx, CreateParams{ProjectID: prj})
	require.NoError(t, err)
	assert.Equal(t, 1, drain())
}

// 快照派生（fork copy、热换、恢复）的新 orb 沿用来源的不可信标记，即使调用方没有传。
func TestCreateFromUntrustedSourceStaysUntrusted(t *testing.T) {
	e := newPoolEnv(t, nil)
	ctx := context.Background()
	prj := e.project("app", nil)
	src, err := e.svc.Create(ctx, CreateParams{ProjectID: prj, Untrusted: true})
	require.NoError(t, err)
	trusted, err := e.svc.Create(ctx, CreateParams{ProjectID: prj})
	require.NoError(t, err)

	copyOrb, err := e.svc.Create(ctx, CreateParams{ProjectID: prj, SnapshotOf: src.ID, SnapshotID: "oryn-snap-" + ids.New("s")})
	require.NoError(t, err)
	assert.True(t, copyOrb.Untrusted, "来源不可信 → 派生 orb 不可信")
	copyOrb, err = e.svc.Create(ctx, CreateParams{ProjectID: prj, SnapshotOf: trusted.ID, SnapshotID: "oryn-snap-" + ids.New("s")})
	require.NoError(t, err)
	assert.False(t, copyOrb.Untrusted)
}
