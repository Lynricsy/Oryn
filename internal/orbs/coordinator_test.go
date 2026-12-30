package orbs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// 建连和脚本时限均短于本地准备。对账不能把活着的准备退回 connecting 或重发。
func TestCoordinatorWaitsForLocalPreparation(t *testing.T) {
	ctx := t.Context()
	b := newBare(t, func(c *Config) { c.SetupTimeout = time.Millisecond; c.ConnectTimeout = 20 * time.Millisecond })
	orb := b.orb(StateConnecting, time.Now().UnixMilli())
	_, err := b.st.DB.ExecContext(ctx, `UPDATE orbs SET coordinator=1 WHERE id=?`, orb.ID)
	require.NoError(t, err)
	a, other := net.Pipe()
	go b.svc.ServeConn(ctx, orb.ID, a)
	session, err := link.NewConnSession(other, true)
	require.NoError(t, err)
	defer session.Close()
	stream, err := session.Open(ctx, link.StreamHeader{T: link.StreamCtl})
	require.NoError(t, err)
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	started := make(chan string, 4)
	ctl := link.NewCtl(stream, link.CtlHandlers{OnRequest: func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
		started <- method
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return apigen.LinkCtlSetupRunResult{Ok: true}, nil
	}})
	require.NoError(t, ctl.Notify("hello", apigen.LinkCtlHelloParams{Features: []string{"coordinator"}}))
	select {
	case method := <-started:
		require.Equal(t, "setup.run", method)
	case <-time.After(3 * time.Second):
		t.Fatal("未启动准备")
	}
	require.Never(t, func() bool { return b.state(orb.ID) != StateSettingUp }, 50*time.Millisecond, 5*time.Millisecond)
	current, err := b.svc.Get(ctx, orb.ID)
	require.NoError(t, err)
	require.NoError(t, b.svc.reconcile(ctx, current, "test"))
	close(release)
	require.Eventually(t, func() bool { return b.state(orb.ID) == StateReady }, 3*time.Second, 10*time.Millisecond)
	require.Empty(t, started)
}

// registerHost 写入内置的 @host provider（同 coordhost.register）。
func registerHost(t *testing.T, st *store.Store) db.Provider {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, st.Q.UpsertHostProvider(ctx, db.UpsertHostProviderParams{
		ID: ids.New("prov"), TokenHash: ids.Hash(ids.Token("opv")), Version: "test",
		Capabilities: `{"freeze":true,"snapshot":false}`, OrbTypes: `[{"name":"host","cpus":0,"memoryMB":0}]`, CreatedAt: 1,
	}))
	p, err := st.Q.GetProviderByName(ctx, HostProviderName)
	require.NoError(t, err)
	return p
}

// H6：「一个真实 provider + @host」时缺省仍选中真实的那个；显式 / 项目默认 / orb_defaults 指向 @host 一律拒绝；
// 协调 orb 固定落在 @host、类型 host。
func TestResolveProviderReservesHost(t *testing.T) {
	ctx := context.Background()
	b := newBare(t, nil)
	host := registerHost(t, b.st)

	p, err := b.svc.resolveProvider(ctx, CreateParams{}, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, b.provID, p.ID, "唯一回退不计入 @host")

	_, err = b.svc.resolveProvider(ctx, CreateParams{Provider: HostProviderName}, nil, nil)
	require.ErrorIs(t, err, ErrNoProvider)
	assert.Contains(t, err.Error(), "reserved")

	hostName := HostProviderName
	_, err = b.svc.resolveProvider(ctx, CreateParams{}, &db.Project{DefaultProvider: &hostName}, nil)
	require.ErrorIs(t, err, ErrNoProvider, "项目默认也不能是 @host")

	_, err = b.svc.resolveProvider(ctx, CreateParams{}, nil, &db.Orb{ProviderID: host.ID})
	require.ErrorIs(t, err, ErrNoProvider, "从协调 orb 派生（fork 连环境）同样拒绝")

	_, err = b.svc.Create(ctx, CreateParams{Provider: HostProviderName})
	require.ErrorIs(t, err, ErrNoProvider)

	orb, err := b.svc.Create(ctx, CreateParams{Coordinator: true})
	require.NoError(t, err)
	assert.True(t, orb.Coordinator)
	assert.Equal(t, host.ID, orb.ProviderID)
	assert.Equal(t, HostType, orb.Type)
	assert.Equal(t, []string{"spawn:"}, b.pending(orb.ID), "spawn 任务进 @host 的队列")
	view, err := View(ctx, b.st.Q, orb)
	require.NoError(t, err)
	require.NotNil(t, view.Coordinator)
	assert.True(t, *view.Coordinator)
}

func TestResolveProviderHostAsOrbDefault(t *testing.T) {
	b := newBare(t, func(c *Config) { c.Defaults.Provider = HostProviderName })
	registerHost(t, b.st)
	_, err := b.svc.resolveProvider(context.Background(), CreateParams{}, nil, nil)
	require.ErrorIs(t, err, ErrNoProvider)
}

func TestCreateCoordinatorWithoutHost(t *testing.T) {
	b := newBare(t, nil)
	_, err := b.svc.Create(context.Background(), CreateParams{Coordinator: true})
	require.ErrorIs(t, err, ErrNoProvider)
}

type coordHome map[string][]byte

func (h coordHome) LoadAll() (map[string][]byte, error) { return h, nil }
func (h coordHome) Modes() (map[string]os.FileMode, error) {
	return map[string]os.FileMode{"models.yml": 0o600}, nil
}

type coordVault struct{}

func (coordVault) Lookup(name string) (string, string, error) {
	switch name {
	case "omp/models/anthropic/apiKey":
		return "sec1", "sk-ant-real", nil
	case "omp/models/exa/apiKey":
		return "sec2", "exa-real", nil
	}
	return "", "", secrets.ErrNotFound
}
func (coordVault) SecretByID(_ context.Context, id string) (string, []string, error) {
	switch id {
	case "sec1":
		return "sk-ant-real", []string{"api.anthropic.com"}, nil
	case "sec2":
		return "exa-real", nil, nil
	}
	return "", nil, secrets.ErrNotFound
}
func (coordVault) GitToken(string) (string, bool) { return "tok", true }
func (coordVault) EnvSecrets() (map[string]string, error) {
	return map[string]string{"NPM_TOKEN": "npm-real"}, nil
}
func (coordVault) GitHosts() ([]string, error) { return []string{"github.com"}, nil }
func (coordVault) ProjectEnv(string) (map[string]string, error) {
	return map[string]string{"PRJ_ONLY": "x"}, nil
}
func (coordVault) ProjectGitHosts(string) ([]string, error) { return nil, nil }

// H6：协调 orb 的 setup 参数只有 models.yml 与 config.yml、模型地址换成协调宿主的代理端口、
// 没有 env 模式密钥 / 环境变量降级的密钥 / git 主机，egress 拒绝 git。
func TestPlanCoordinator(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t, ctx, t.TempDir())
	t.Cleanup(func() { _ = st.Close() })
	repo := "https://github.com/owner/repo"
	prj := ids.New("prj")
	require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: prj, Name: "p", RepoUrl: &repo, CreatedAt: 1, UpdatedAt: 1}))

	models := "providers:\n  anthropic:\n    apiKey: ${oryn:secret:omp/models/anthropic/apiKey}\n  exa:\n    apiKey: ${oryn:secret:omp/models/exa/apiKey}\n"
	d := &DefaultSetup{
		Store: st, Vault: coordVault{}, CoordinatorEgressAddr: "127.0.0.1:9911",
		Home: coordHome{
			"models.yml": []byte(models), "config.yml": []byte("theme: dark\n"),
			"mcp.json": []byte("{}"), "AGENTS.md": []byte("x"), "skills/a/SKILL.md": []byte("x"),
			"extensions/e.ts": []byte("x"), "agents/a.md": []byte("x"), "commands/c.md": []byte("x"),
		},
	}
	plan, err := d.Plan(ctx, db.Orb{ID: "orb-c", Coordinator: true, ProjectID: &prj})
	require.NoError(t, err)

	paths := []string{}
	files := map[string]string{}
	for _, f := range plan.Params.OmpHome {
		paths = append(paths, f.Path)
		b, err := base64.StdEncoding.DecodeString(f.ContentB64)
		require.NoError(t, err)
		files[f.Path] = string(b)
	}
	assert.Equal(t, []string{"config.yml", "models.yml"}, paths)
	assert.Contains(t, files["models.yml"], "http://127.0.0.1:9911/llm/anthropic")
	assert.NotContains(t, files["models.yml"], "sk-ant-real")
	assert.NotContains(t, files["models.yml"], "7811")
	assert.Empty(t, plan.Params.Env, "env 模式密钥与降级密钥都不下发")
	assert.NotContains(t, plan.Params.Env, "PRJ_ONLY", "项目环境变量不下发给协调宿主")
	assert.Empty(t, plan.Params.GitHosts)
	assert.Nil(t, plan.Params.Repo, "不取项目")
	assert.Nil(t, plan.Params.Scripts.Setup)
	assert.True(t, plan.Egress.NoGit)
	assert.Contains(t, plan.Egress.Routes, "anthropic")
	require.NotNil(t, plan.Egress.Web, "没有助手设置时联网缺省开")
	assert.Empty(t, plan.Egress.MCP, "mcp.json 里没有服务器时不下发 mcp.json、没有 MCP 路由")

	// 内置技能与主 Bot 的技能（M41）：设了 CoordinatorSkill / BotSkills 时并入 omp-home（主人 omp-home 里的 skills/ 仍不下发）
	d.CoordinatorSkill = func() map[string][]byte {
		return map[string][]byte{"skills/oryn/SKILL.md": []byte("---\nname: oryn\n---\n"), "skills/oryn/domains/x.md": []byte("x")}
	}
	d.BotSkills = func(context.Context) (map[string][]byte, error) {
		return map[string][]byte{"skills/bot-tone/SKILL.md": []byte("---\nname: \"bot-tone\"\n---\n")}, nil
	}
	withSkill, err := d.Plan(ctx, db.Orb{ID: "orb-c", Coordinator: true, ProjectID: &prj})
	require.NoError(t, err)
	got := map[string]apigen.LinkCtlOmpHomeFile{}
	for _, f := range withSkill.Params.OmpHome {
		got[f.Path] = f
	}
	assert.Len(t, got, 5)
	require.Contains(t, got, "skills/oryn/SKILL.md")
	assert.Equal(t, 0o644, got["skills/oryn/SKILL.md"].Mode)
	require.Contains(t, got, "skills/bot-tone/SKILL.md")
	assert.NotContains(t, got, "skills/a/SKILL.md")
	d.BotSkills = func(context.Context) (map[string][]byte, error) { return nil, errors.New("db down") }
	_, err = d.Plan(ctx, db.Orb{ID: "orb-c", Coordinator: true, ProjectID: &prj})
	require.Error(t, err, "读不到 Bot 技能时不带着残缺的技能启动")
	d.CoordinatorSkill, d.BotSkills = nil, nil

	// 对照：同样的配置给普通 orb 时 7811、git 主机与 env 密钥都在
	normal, err := d.Plan(ctx, db.Orb{ID: "orb-n", ProjectID: &prj})
	require.NoError(t, err)
	assert.False(t, normal.Egress.NoGit)
	assert.NotEmpty(t, normal.Params.Env)
	assert.Equal(t, "x", normal.Params.Env["PRJ_ONLY"])
	assert.Greater(t, len(normal.Params.OmpHome), 2)
}

// M19 1.2：全局 mcp.json 里助手可用的 HTTP / SSE 服务器经 /mcp/m<i> 下发（沙箱里的 mcp.json 不含头，头只在出站路由里）；
// 助手设置关掉的服务器不下发；关闭联网后 Egress.Web 为 nil；放行表来自 coordinator.web_allow_hosts。
func TestPlanCoordinatorMCPAndWeb(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t, ctx, t.TempDir())
	t.Cleanup(func() { _ = st.Close() })
	mcp := `{"mcpServers": {
		"search": {"type": "http", "url": "https://mcp.example.com/v1", "headers": {"Authorization": "Bearer ${NPM_TOKEN}"}},
		"events": {"type": "sse", "url": "http://10.0.0.2:8080/sse"},
		"local": {"command": "npx"},
		"off": {"type": "http", "url": "https://off.example.com"}
	}}`
	d := &DefaultSetup{
		Store: st, Vault: coordVault{}, CoordinatorEgressAddr: "127.0.0.1:9911", CoordinatorWebAllow: []string{"intra.example.com"},
		CoordinatorMCPToken: "mcp-secret-token",
		Home:                coordHome{"models.yml": []byte("providers: {}\n"), "config.yml": []byte("theme: dark\n"), "mcp.json": []byte(mcp)},
	}
	sandboxMCP := func(p SetupPlan) string {
		for _, f := range p.Params.OmpHome {
			if f.Path == "mcp.json" {
				assert.Equal(t, 0o600, f.Mode)
				b, err := base64.StdEncoding.DecodeString(f.ContentB64)
				require.NoError(t, err)
				return string(b)
			}
		}
		return ""
	}
	require.NoError(t, st.Q.UpsertAssistantSettings(ctx, db.UpsertAssistantSettingsParams{WebAccess: 1, DisabledMcp: `["off"]`, UpdatedAt: 1}))
	plan, err := d.Plan(ctx, db.Orb{ID: "orb-c", Coordinator: true})
	require.NoError(t, err)
	require.NotNil(t, plan.Egress.Web)
	assert.Equal(t, []string{"intra.example.com"}, plan.Egress.Web.AllowHosts)
	got := sandboxMCP(plan)
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal([]byte(got), &doc))
	// 地址前缀与凭据头都引用环境变量：协调宿主只给全局助手的 agent 设置它们，出站代理核对凭据（D10）
	tokHdr := map[string]any{"X-Oryn-MCP-Token": "${ORYN_MCP_TOKEN}"}
	assert.Equal(t, map[string]map[string]any{
		"events": {"type": "sse", "url": "${ORYN_MCP_BASE}/mcp/m0", "headers": tokHdr},
		"search": {"type": "http", "url": "${ORYN_MCP_BASE}/mcp/m1", "headers": tokHdr},
	}, doc.MCPServers, "按名字排序取路由键；stdio 与关掉的不下发")
	assert.NotContains(t, got, "npm-real")
	assert.NotContains(t, got, "Authorization")
	assert.NotContains(t, got, "mcp-secret-token", "凭据本身不进沙箱里的文件")
	assert.Equal(t, "mcp-secret-token", plan.Egress.MCPToken)
	assert.Equal(t, map[string]egress.MCPRoute{
		"m0": {Name: "events", URL: "http://10.0.0.2:8080/sse", Headers: map[string]string{}},
		"m1": {Name: "search", URL: "https://mcp.example.com/v1", Headers: map[string]string{"Authorization": "Bearer npm-real"}},
	}, plan.Egress.MCP, "鉴权头只在出站路由里（env 模式密钥展开）")

	// 关闭联网、关掉全部服务器：没有正向代理，也不下发 mcp.json
	require.NoError(t, st.Q.UpsertAssistantSettings(ctx, db.UpsertAssistantSettingsParams{WebAccess: 0, DisabledMcp: `["off","search","events"]`, UpdatedAt: 2}))
	plan, err = d.Plan(ctx, db.Orb{ID: "orb-c", Coordinator: true})
	require.NoError(t, err)
	assert.Nil(t, plan.Egress.Web)
	assert.Empty(t, sandboxMCP(plan))
	assert.Empty(t, plan.Egress.MCP)
}

// M26 4.1：研究总开关与 MCP 检查都开着时，mcp_tools 里名单非空的服务器在出站路由上带 ResearchTools，其余路由为 nil
// （研究凭据 403）；研究凭据进 Policy，不进沙箱里的 mcp.json；任一开关关掉后所有路由都不开放给研究。
func TestCoordinatorResearchTools(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t, ctx, t.TempDir())
	t.Cleanup(func() { _ = st.Close() })
	mcp := `{"mcpServers": {
		"events": {"type": "sse", "url": "http://10.0.0.2:8080/sse"},
		"mail": {"type": "http", "url": "https://mail.example.com/mcp"},
		"search": {"type": "http", "url": "https://mcp.example.com/v1"}
	}}`
	d := &DefaultSetup{
		Store: st, Vault: coordVault{}, CoordinatorMCPToken: "mcp-secret-token", CoordinatorResearchToken: "mcp-research-token",
		Home: coordHome{"models.yml": []byte("providers: {}\n"), "mcp.json": []byte(mcp)},
	}
	research := func(p SetupPlan) map[string][]string {
		out := map[string][]string{}
		for k, rt := range p.Egress.MCP {
			out[k] = rt.ResearchTools
		}
		return out
	}

	// 没有研究设置行：任何路由都不开放给研究，研究凭据照样进 Policy
	plan, err := d.Plan(ctx, db.Orb{ID: "orb-c", Coordinator: true})
	require.NoError(t, err)
	assert.Equal(t, "mcp-research-token", plan.Egress.MCPResearchToken)
	assert.Equal(t, map[string][]string{"m0": nil, "m1": nil, "m2": nil}, research(plan))

	put := func(enabled, mcpOn int64, tools string) {
		require.NoError(t, st.Q.UpsertResearchSettings(ctx, db.UpsertResearchSettingsParams{
			Enabled: enabled, Web: 1, Mine: 1, Internal: 1, Mcp: mcpOn, DailyUsd: 20, McpTools: tools, UpdatedAt: 1,
		}))
	}
	put(1, 1, `{"mail": ["list_messages", "read_message"], "search": [], "gone": ["x"]}`)
	plan, err = d.Plan(ctx, db.Orb{ID: "orb-c", Coordinator: true})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"m0": nil, "m1": {"list_messages", "read_message"}, "m2": nil}, research(plan),
		"空名单与没勾选的服务器不开放；配置里不存在的服务器忽略")
	for _, f := range plan.Params.OmpHome {
		b, err := base64.StdEncoding.DecodeString(f.ContentB64)
		require.NoError(t, err)
		assert.NotContains(t, string(b), "mcp-research-token", f.Path)
		assert.NotContains(t, string(b), "list_messages", f.Path)
	}

	// 总开关或 MCP 检查关掉：不开放
	for _, c := range [][2]int64{{0, 1}, {1, 0}} {
		put(c[0], c[1], `{"mail": ["list_messages"]}`)
		plan, err = d.Plan(ctx, db.Orb{ID: "orb-c", Coordinator: true})
		require.NoError(t, err)
		assert.Equal(t, map[string][]string{"m0": nil, "m1": nil, "m2": nil}, research(plan), c)
	}

	// 解析不了的名单按空处理
	put(1, 1, `not json`)
	plan, err = d.Plan(ctx, db.Orb{ID: "orb-c", Coordinator: true})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"m0": nil, "m1": nil, "m2": nil}, research(plan))
}

// H6：ServeConn 只服务处于可接 link 状态的协调 orb；成功时走与 WebSocket link 相同的 hello / setup 流程，
// HasFeature 反映 hello 的特性表，对端断开后返回。
func TestServeConn(t *testing.T) {
	ctx := context.Background()
	drv := newFakeDriver()
	h := newHarness(t, drv, nil, nil)
	host := registerHost(t, h.st)
	mk := func(state string, coordinator bool, prov string) string {
		id := ids.Orb()
		require.NoError(t, h.st.Q.CreateOrb(ctx, db.CreateOrbParams{
			ID: id, ProviderID: prov, Type: "host", State: state, StateChangedAt: 1,
			TokenHash: ids.Hash(orbToken(h.svc.cfg.TokenKey, id, 0)), CreatedAt: 1, Coordinator: coordinator,
		}))
		return id
	}
	closed := func(c net.Conn) bool {
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, err := c.Read(make([]byte, 1))
		return err != nil && !errors.Is(err, os.ErrDeadlineExceeded)
	}

	for _, tc := range []struct {
		name string
		id   string
	}{
		{"普通 orb", mk(StateConnecting, false, h.provID)},
		{"协调 orb 已删除", mk(StateDeleted, true, host.ID)},
		{"协调 orb 已冻结", mk(StateFrozen, true, host.ID)},
		{"不存在", "orb-nope"},
	} {
		a, b := net.Pipe()
		err := h.svc.ServeConn(ctx, tc.id, a)
		assert.Error(t, err, tc.name)
		assert.True(t, closed(b), "%s：conn 被关闭", tc.name)
	}

	id := mk(StateConnecting, true, host.ID)
	a, b := net.Pipe()
	served := make(chan error, 1)
	go func() { served <- h.svc.ServeConn(ctx, id, a) }()
	sess, err := link.NewConnSession(b, true)
	require.NoError(t, err)
	st, err := sess.Open(ctx, link.StreamHeader{T: link.StreamCtl})
	require.NoError(t, err)
	ctl := link.NewCtl(st, link.CtlHandlers{OnRequest: func(_ context.Context, method string, _ json.RawMessage) (any, error) {
		if method == "setup.run" || method == "resume.run" {
			return apigen.LinkCtlSetupRunResult{Ok: true}, nil
		}
		return nil, link.ErrMethodNotFound
	}})
	assert.False(t, h.svc.HasFeature(id, FeatureCoordinator), "hello 之前没有特性")
	require.NoError(t, ctl.Notify("hello", apigen.LinkCtlHelloParams{
		OrbdVersion: "dev", AgentVersion: "omp/test", Os: "linux", Arch: "amd64",
		Threads: []apigen.LinkCtlHelloThread{}, Features: []string{FeatureCoordinator},
	}))
	h.waitState(id, StateReady, 10*time.Second)
	assert.True(t, h.svc.HasFeature(id, FeatureCoordinator))
	assert.False(t, h.svc.HasFeature(id, "threads"))
	assert.False(t, h.svc.HasFeature("orb-other", FeatureCoordinator))

	require.NoError(t, sess.Close())
	select {
	case err := <-served:
		assert.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("对端断开后 ServeConn 没有返回")
	}
	require.Eventually(t, func() bool { return !h.svc.HasFeature(id, FeatureCoordinator) }, 5*time.Second, 20*time.Millisecond)
}
