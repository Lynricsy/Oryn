package orbs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func decodeOmpFiles(t *testing.T, files []apigen.LinkCtlOmpHomeFile) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range files {
		b, err := base64.StdEncoding.DecodeString(f.ContentB64)
		require.NoError(t, err)
		out[f.Path] = string(b)
	}
	return out
}

func oauthRouteKey(t *testing.T, raw string) string {
	t.Helper()
	c, err := agentcfg.MCPCanonical(raw)
	require.NoError(t, err)
	return agentcfg.MCPRouteKey(c)
}

// M43 Step 5：普通 orb 的全局与项目层 mcp.json 里的 OAuth 服务器改写到出站代理；同一个服务器（URL 写法不同）合并成
// 一条路由；client secret 与令牌不出现在下发的任何文件与环境变量里（R4）；非 OAuth 服务器逐字节不变。
func TestPlanMCPOAuth(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	prj := ids.New("prj")
	require.NoError(t, st.Q.CreateProject(ctx, db.CreateProjectParams{ID: prj, Name: "p", CreatedAt: 1, UpdatedAt: 1}))

	const sentinel = "SENTINEL-CLIENT-SECRET"
	global := `{"mcpServers": {
		"linear": {"url": "https://MCP.example.com:443/v1/", "oauth": {"clientId": "cid", "clientSecret": "` + sentinel + `"},
			"headers": {"Authorization": "Bearer stale", "X-Team": "${PRJ_ONLY}"}},
		"plain": {"type": "http", "url": "https://plain.example.com/mcp", "headers": {"Authorization": "Bearer ${NPM_TOKEN}"}}
	}}`
	project := `{"mcpServers": {"lin": {"type": "http", "url": "https://mcp.example.com/v1", "auth": {"type": "oauth", "clientSecret": "` + sentinel + `"}}}}`
	d := &DefaultSetup{
		Store: st, Vault: coordVault{},
		Home: coordHome{"models.yml": []byte("providers: {}\n"), "mcp.json": []byte(global)},
		Projects: &fakeProjects{
			files: map[string]map[string][]byte{prj: {"mcp.json": []byte(project)}},
			modes: map[string]map[string]os.FileMode{prj: {"mcp.json": 0o600}},
		},
	}
	plan, err := d.Plan(ctx, db.Orb{ID: "orb-n", ProjectID: &prj})
	require.NoError(t, err)

	key := oauthRouteKey(t, "https://mcp.example.com/v1")
	home := decodeOmpFiles(t, plan.Params.OmpHome)
	require.NotNil(t, plan.Params.ProjectConfig)
	prjFiles := decodeOmpFiles(t, plan.Params.ProjectConfig.Files)

	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal([]byte(home["mcp.json"]), &doc))
	assert.Equal(t, map[string]any{"type": "http", "url": "http://" + agentcfg.EgressAddr + "/mcp/" + key}, doc.MCPServers["linear"])
	assert.Equal(t, "Bearer ${NPM_TOKEN}", doc.MCPServers["plain"]["headers"].(map[string]any)["Authorization"], "非 OAuth 服务器原样")
	require.NoError(t, json.Unmarshal([]byte(prjFiles["mcp.json"]), &doc))
	assert.Equal(t, map[string]any{"type": "http", "url": "http://" + agentcfg.EgressAddr + "/mcp/" + key}, doc.MCPServers["lin"])

	assert.True(t, plan.Egress.MCPOrbOpen)
	assert.Equal(t, map[string]egress.MCPRoute{
		key: {URL: "https://MCP.example.com:443/v1/", Headers: map[string]string{"X-Team": "x"}, OAuthKey: key, Names: []string{"linear", "lin"}},
	}, plan.Egress.MCP, "全局与项目同一服务器合并；头在路由里展开，Authorization 不留")

	// R4：哨兵 secret 不在任何下发内容里
	for path, c := range home {
		assert.NotContains(t, c, sentinel, path)
		assert.NotContains(t, c, "Bearer stale", path)
	}
	for path, c := range prjFiles {
		assert.NotContains(t, c, sentinel, path)
	}
	for k, v := range plan.Params.Env {
		assert.False(t, strings.Contains(v, sentinel), k)
	}
}

// R10：没有 OAuth 服务器时 mcp.json 逐字节不变，没有 MCP 路由，/mcp/ 不对 orb 开放。
func TestPlanMCPOAuthNoServers(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	raw := "{\n  \"mcpServers\": {\"plain\": {\"url\": \"https://plain.example.com/mcp\"}, \"local\": {\"command\": \"npx\"}}\n}\n"
	d := &DefaultSetup{Store: st, Vault: coordVault{}, Home: coordHome{"mcp.json": []byte(raw)}}
	plan, err := d.Plan(ctx, db.Orb{ID: "orb-n"})
	require.NoError(t, err)
	assert.Equal(t, raw, decodeOmpFiles(t, plan.Params.OmpHome)["mcp.json"])
	assert.Empty(t, plan.Egress.MCP)
	assert.False(t, plan.Egress.MCPOrbOpen)

	// 不是合法 JSON：原样下发
	d.Home = coordHome{"mcp.json": []byte("{oops")}
	plan, err = d.Plan(ctx, db.Orb{ID: "orb-n"})
	require.NoError(t, err)
	assert.Equal(t, "{oops", decodeOmpFiles(t, plan.Params.OmpHome)["mcp.json"])
}

// 协调宿主：OAuth 服务器以路由键为键（与普通 orb 同一条凭据），其余仍是 m<i>；仍要求助手凭据（MCPOrbOpen 为假）。
func TestCoordinatorMCPOAuthRouteKey(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	mcp := `{"mcpServers": {
		"linear": {"url": "https://mcp.example.com/v1", "oauth": {}},
		"search": {"type": "http", "url": "https://search.example.com/v1"}
	}}`
	d := &DefaultSetup{
		Store: st, Vault: coordVault{}, CoordinatorMCPToken: "tok",
		Home: coordHome{"models.yml": []byte("providers: {}\n"), "mcp.json": []byte(mcp)},
	}
	plan, err := d.Plan(ctx, db.Orb{ID: "orb-c", Coordinator: true})
	require.NoError(t, err)
	key := oauthRouteKey(t, "https://mcp.example.com/v1")
	assert.False(t, plan.Egress.MCPOrbOpen)
	lk := coordOAuthRouteKey(key, "linear")
	assert.Equal(t, map[string]egress.MCPRoute{
		lk:   {Name: "linear", URL: "https://mcp.example.com/v1", Headers: map[string]string{}, OAuthKey: key, Names: []string{"linear"}},
		"m0": {Name: "search", URL: "https://search.example.com/v1", Headers: map[string]string{}},
	}, plan.Egress.MCP)
	var doc struct {
		MCPServers map[string]map[string]any `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal([]byte(decodeOmpFiles(t, plan.Params.OmpHome)["mcp.json"]), &doc))
	assert.Equal(t, "${ORYN_MCP_BASE}/mcp/"+lk, doc.MCPServers["linear"]["url"])
	assert.Equal(t, "${ORYN_MCP_BASE}/mcp/m0", doc.MCPServers["search"]["url"])
}

// M42 × M43：协调宿主上同一 OAuth 地址配了两个名字、请求头不同（如不同租户）时，每个名字一条路由，带各自的 Name 与
// 请求头（守门人按 Name 取工具级覆盖，后一个名字的头不会覆盖前一个），只共享 OAuthKey；MCPRouteUsers 按 OAuthKey
// 收集两个名字。路由键与顺序无关：关掉第一个名字后，第二个名字的键不变，第一个名字的旧键不再存在（不会指到第二个）。
func TestCoordinatorMCPOAuthAliases(t *testing.T) {
	mcp := []byte(`{"mcpServers": {
		"notion-a": {"url": "https://mcp.notion.example/v1", "oauth": {}, "headers": {"X-Workspace": "a"}},
		"notion-b": {"url": "https://MCP.notion.example/v1/", "oauth": {}, "headers": {"X-Workspace": "b"}}
	}}`)
	d := &DefaultSetup{Vault: coordVault{}}
	key := oauthRouteKey(t, "https://mcp.notion.example/v1")
	require.Equal(t, key, oauthRouteKey(t, "https://MCP.notion.example/v1/"), "两种写法是同一个服务器")
	ka, kb := coordOAuthRouteKey(key, "notion-a"), coordOAuthRouteKey(key, "notion-b")
	require.NotEqual(t, ka, kb)
	routeA := egress.MCPRoute{Name: "notion-a", URL: "https://mcp.notion.example/v1", Headers: map[string]string{"X-Workspace": "a"}, OAuthKey: key, Names: []string{"notion-a"}}
	routeB := egress.MCPRoute{Name: "notion-b", URL: "https://MCP.notion.example/v1/", Headers: map[string]string{"X-Workspace": "b"}, OAuthKey: key, Names: []string{"notion-b"}}

	var plan SetupPlan
	require.NoError(t, d.coordinatorMCP(&plan, mcp, nil, nil))
	assert.Equal(t, map[string]egress.MCPRoute{ka: routeA, kb: routeB}, plan.Egress.MCP)
	s := &Service{policies: map[string]egress.Policy{"orb-c": plan.Egress, "orb-x": {}}}
	assert.Equal(t, map[string][]string{"orb-c": {"notion-a", "notion-b"}}, s.MCPRouteUsers(key))
	assert.Empty(t, s.MCPRouteUsers("other"))

	// 运行中关掉 notion-a：出站策略立即换新，旧 agent 还拿着 ka；ka 不能落到 notion-b 上
	var after SetupPlan
	require.NoError(t, d.coordinatorMCP(&after, mcp, map[string]bool{"notion-a": true}, nil))
	assert.Equal(t, map[string]egress.MCPRoute{kb: routeB}, after.Egress.MCP)
	_, stale := after.Egress.MCP[ka]
	assert.False(t, stale)
}
