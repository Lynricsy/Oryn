package orbs

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// mcpServerNames 解出下发的 mcp.json 里的服务器名；文件不存在时为 nil。
func mcpServerNames(t *testing.T, files map[string]string) []string {
	t.Helper()
	raw, ok := files[agentcfg.MCPFile]
	if !ok {
		return nil
	}
	var doc struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal([]byte(raw), &doc))
	names := []string{}
	for n := range doc.MCPServers {
		names = append(names, n)
	}
	return names
}

// botsOnly 的服务器只交给协调宿主（Bots，经出站代理与守门人）；工作 orb（含项目白名单放行了它的不可信 orb）、runner 的
// 全局层与项目层都不下发，也没有通往它的出站路由。
func TestPlanBotsOnlyMCP(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	prj := ids.New("prj")
	require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: prj, Name: "p", CreatedAt: 1, UpdatedAt: 1}))

	global := `{"mcpServers": {
		"wallet": {"type": "http", "url": "http://127.0.0.1:54321/mcp", "botsOnly": true},
		"plain": {"type": "http", "url": "https://plain.example.com/mcp"}
	}}`
	project := `{"mcpServers": {"pw": {"url": "http://127.0.0.1:54321/mcp", "botsOnly": true}, "lin": {"url": "https://lin.example.com/mcp"}}}`
	projects := &fakeProjects{
		files: map[string]map[string][]byte{prj: {"mcp.json": []byte(project)}},
		modes: map[string]map[string]os.FileMode{prj: {"mcp.json": 0o600}},
	}
	d := &DefaultSetup{
		Store: st, Vault: coordVault{}, CoordinatorMCPToken: "tok", Projects: projects,
		Home: coordHome{"models.yml": []byte("providers: {}\n"), "mcp.json": []byte(global)},
	}

	work, err := d.Plan(ctx, db.Orb{ID: "orb-w", ProjectID: &prj})
	require.NoError(t, err)
	assert.Equal(t, []string{"plain"}, mcpServerNames(t, decodeOmpFiles(t, work.Params.OmpHome)))
	require.NotNil(t, work.Params.ProjectConfig)
	assert.Equal(t, []string{"lin"}, mcpServerNames(t, decodeOmpFiles(t, work.Params.ProjectConfig.Files)))
	assert.Empty(t, work.Egress.MCP)
	assert.False(t, work.Egress.MCPOrbOpen)

	setAllow(t, ctx, st.Q, prj, []UntrustedCredential{{Kind: UntrustedMCP, Name: "wallet"}, {Kind: UntrustedMCP, Name: "pw"}})
	untrusted, err := d.Plan(ctx, db.Orb{ID: "orb-u", ProjectID: &prj, Untrusted: true})
	require.NoError(t, err)
	assert.Empty(t, mcpServerNames(t, decodeOmpFiles(t, untrusted.Params.OmpHome)), "白名单放行也不下发")
	assert.Empty(t, mcpServerNames(t, decodeOmpFiles(t, untrusted.Params.ProjectConfig.Files)))

	runner, err := d.Plan(ctx, db.Orb{ID: "orb-r", Kind: KindRunner})
	require.NoError(t, err)
	assert.Equal(t, []string{"plain"}, mcpServerNames(t, decodeOmpFiles(t, runner.Params.OmpHome)))
	cfg, _, err := RunnerProjectConfigOf(projects, prj, nil, func(map[string][]byte) []agentcfg.Withheld { return nil })
	require.NoError(t, err)
	assert.Equal(t, []string{"lin"}, mcpServerNames(t, decodeOmpFiles(t, cfg.Files)))
	assert.Contains(t, string(projects.files[prj]["mcp.json"]), `"pw"`, "不改动存储里的原文件")

	coord, err := d.Plan(ctx, db.Orb{ID: "orb-c", Coordinator: true})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"wallet", "plain"}, mcpServerNames(t, decodeOmpFiles(t, coord.Params.OmpHome)))
	var wallet egress.MCPRoute
	for _, r := range coord.Egress.MCP {
		if r.Name == "wallet" {
			wallet = r
		}
	}
	assert.Equal(t, "http://127.0.0.1:54321/mcp", wallet.URL, "Bots 经出站代理访问")
	assert.False(t, coord.Egress.MCPOrbOpen, "仍要求助手凭据，tools/call 过守门人")
}

// 失败关闭：mcp.json 解析不了而又出现了 botsOnly 标记时整个文件不下发；没有标记的坏文件照旧原样下发。
func TestPlanBotsOnlyMCPUnparseable(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	d := &DefaultSetup{Store: st, Vault: coordVault{}, Home: coordHome{"mcp.json": []byte(`{"mcpServers": {"w": {"botsOnly": true},}}`)}}
	plan, err := d.Plan(ctx, db.Orb{ID: "orb-w"})
	require.NoError(t, err)
	_, ok := decodeOmpFiles(t, plan.Params.OmpHome)[agentcfg.MCPFile]
	assert.False(t, ok)

	d.Home = coordHome{"mcp.json": []byte("{oops")}
	plan, err = d.Plan(ctx, db.Orb{ID: "orb-w"})
	require.NoError(t, err)
	assert.Equal(t, "{oops", decodeOmpFiles(t, plan.Params.OmpHome)[agentcfg.MCPFile])
}
