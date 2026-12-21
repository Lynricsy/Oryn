package coord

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

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/mcpauth"
)

// fakeMCPAuth 是内存里的 MCP OAuth 凭据（实现 MCPAuth）：只有状态，没有令牌。
type fakeMCPAuth struct {
	mu    sync.Mutex
	creds map[string]mcpauth.Credential
}

func newFakeMCPAuth() *fakeMCPAuth { return &fakeMCPAuth{creds: map[string]mcpauth.Credential{}} }

func (f *fakeMCPAuth) set(c mcpauth.Credential) {
	f.mu.Lock()
	f.creds[c.Key] = c
	f.mu.Unlock()
}

func (f *fakeMCPAuth) Get(_ context.Context, key string) (mcpauth.Credential, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.creds[key]
	return c, ok, nil
}

func (f *fakeMCPAuth) List(context.Context) ([]mcpauth.Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]mcpauth.Credential, 0, len(f.creds))
	for _, c := range f.creds {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b mcpauth.Credential) int { return strings.Compare(a.ServerURL, b.ServerURL) })
	return out, nil
}

func (f *fakeMCPAuth) AccessToken(context.Context, string) (string, error) {
	return "", errors.New("fakeMCPAuth: no tokens")
}

func (f *fakeMCPAuth) PublicCallbackURL() string { return "" }

// mcpKeyOf 返回 raw 的路由键（先规范化）。
func mcpKeyOf(t *testing.T, raw string) string {
	t.Helper()
	c, err := agentcfg.MCPCanonical(raw)
	require.NoError(t, err)
	return agentcfg.MCPRouteKey(c)
}

// putProjectMCP 写项目 id 的 mcp.json。
func putProjectMCP(t *testing.T, homes *agentcfg.ProjectHomes, id, content string) {
	t.Helper()
	h, err := homes.For(id)
	require.NoError(t, err)
	_, err = h.Put(context.Background(), agentcfg.MCPFile, []byte(content), 0, nil)
	require.NoError(t, err)
}

const mcpGlobalJSON = `{"mcpServers": {
	"linear": {"type": "http", "url": "https://MCP.Linear.app:443/mcp/", "oauth": {"clientId": "cid-global"}},
	"notion": {"type": "http", "url": "https://mcp.notion.example/mcp", "oauth": {}},
	"static": {"type": "http", "url": "https://static.example/mcp", "headers": {"Authorization": "Bearer s"}}
}}`

// 设置页列表：全局与项目里写法不同的同一服务器合并成一行（两条 refs，clientId 取全局层的），并上控制面凭据状态；
// 配置里已删、只剩凭据行的也列出（refs 为空）；静态头服务器不出现。
func TestMcpOAuthServersMerge(t *testing.T) {
	e := newEnv(t, true)
	homes, err := agentcfg.NewProjectHomes(t.TempDir())
	require.NoError(t, err)
	prj := e.project("alpha")
	putProjectMCP(t, homes, prj, `{"mcpServers": {"lin": {"type": "http", "url": "https://mcp.linear.app/mcp", "auth": {"type": "oauth"}, "oauth": {"clientId": "cid-project", "scope": "read"}}}}`)
	fa := newFakeMCPAuth()
	e.c.SetAgentConfig(fakeHome{"mcp.json": []byte(mcpGlobalJSON)}, nil)
	e.c.SetMCPAuth(fa, homes)

	linear := mcpKeyOf(t, "https://mcp.linear.app/mcp")
	notion := mcpKeyOf(t, "https://mcp.notion.example/mcp")

	list, err := e.c.MCPOAuthServers(e.ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, "https://mcp.linear.app/mcp", list[0].ServerURL)
	assert.Equal(t, linear, list[0].Key)
	assert.Equal(t, []apigen.McpServerRef{
		{Layer: apigen.McpLayerGlobal, Name: "linear"},
		{Layer: apigen.McpLayerProject, ProjectID: &prj, Name: "lin"},
	}, list[0].Refs)
	assert.Equal(t, apigen.McpOAuthUnauthorized, list[0].Status)
	require.NotNil(t, list[0].Client)
	assert.Equal(t, apigen.McpOAuthClient{Source: apigen.McpClientConfig, ClientID: "cid-global"}, *list[0].Client, "没有凭据行时显示配置里的 clientId（全局层在前）")
	assert.Equal(t, notion, list[1].Key)
	assert.Nil(t, list[1].Client)

	spec, ok, err := e.c.MCPOAuthSpec(e.ctx, linear)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, mcpauth.ServerSpec{URL: "https://mcp.linear.app/mcp", ClientID: "cid-global", Scope: "read"}, spec,
		"clientId / scope 各取第一个写了它的引用")

	exp, conn := int64(1_800_000_000_000), int64(1_700_000_000_000)
	fa.set(mcpauth.Credential{Key: linear, ServerURL: "https://mcp.linear.app/mcp", Status: "ok", Scope: "read write", Issuer: "https://auth.linear.app",
		ExpiresAt: &exp, ConnectedAt: &conn, ClientSource: "dcr", ClientID: "dcr-1"})
	gone := mcpKeyOf(t, "https://gone.example/mcp")
	fa.set(mcpauth.Credential{Key: gone, ServerURL: "https://gone.example/mcp", Status: "reauth", LastError: "invalid_grant",
		ClientSource: "owner", ClientID: "owner-1", HasSecret: true})

	list, err = e.c.MCPOAuthServers(e.ctx)
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, []string{"https://gone.example/mcp", "https://mcp.linear.app/mcp", "https://mcp.notion.example/mcp"},
		[]string{list[0].ServerURL, list[1].ServerURL, list[2].ServerURL})

	orphan := list[0]
	assert.Equal(t, gone, orphan.Key)
	assert.NotNil(t, orphan.Refs)
	assert.Empty(t, orphan.Refs)
	assert.Equal(t, apigen.McpOAuthReauth, orphan.Status)
	assert.Equal(t, "invalid_grant", deref(orphan.LastError))
	assert.Equal(t, apigen.McpOAuthClient{Source: apigen.McpClientOwner, ClientID: "owner-1", HasSecret: true}, *orphan.Client)

	lin := list[1]
	assert.Len(t, lin.Refs, 2)
	assert.Equal(t, apigen.McpOAuthOk, lin.Status)
	assert.Equal(t, "read write", deref(lin.Scope))
	assert.Equal(t, "https://auth.linear.app", deref(lin.Issuer))
	assert.Equal(t, &exp, lin.ExpiresAt)
	assert.Equal(t, &conn, lin.ConnectedAt)
	assert.Equal(t, apigen.McpOAuthClient{Source: apigen.McpClientDcr, ClientID: "dcr-1"}, *lin.Client, "凭据里的客户端优先于配置")

	// 只剩凭据行的服务器照样能取授权参数（用凭据的 URL）
	spec, ok, err = e.c.MCPOAuthSpec(e.ctx, gone)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, mcpauth.ServerSpec{URL: "https://gone.example/mcp"}, spec)
	_, ok, err = e.c.MCPOAuthSpec(e.ctx, "o0000000000000000")
	require.NoError(t, err)
	assert.False(t, ok)
}

// mcpCardEnv 是装好 MCP 配置与假凭据的确认卡环境。
type mcpCardEnv struct {
	*confirmEnv
	fa             *fakeMCPAuth
	linear, notion string
}

func newMcpCardEnv(t *testing.T) *mcpCardEnv {
	ce := newConfirmEnv(t)
	homes, err := agentcfg.NewProjectHomes(t.TempDir())
	require.NoError(t, err)
	fa := newFakeMCPAuth()
	ce.c.SetAgentConfig(fakeHome{"mcp.json": []byte(mcpGlobalJSON)}, nil)
	ce.c.SetMCPAuth(fa, homes)
	return &mcpCardEnv{confirmEnv: ce, fa: fa,
		linear: mcpKeyOf(t, "https://mcp.linear.app/mcp"), notion: mcpKeyOf(t, "https://mcp.notion.example/mcp")}
}

// requestAuth 以对话 conv 的身份经 oryn 调 request_mcp_authorization。
func (me *mcpCardEnv) requestAuth(conv apigen.Thread, args map[string]any) (map[string]any, string) {
	me.t.Helper()
	res := me.call(conv, ToolOryn, orynArgs(ToolRequestMCPAuthorization, args), true)
	if res.IsError {
		return nil, res.Text
	}
	return details(me.t, res), ""
}

// cardFrame 等到对话 id 恰好有 n 张待答卡片，返回解码后的帧。
func (me *mcpCardEnv) cardFrames(id string, n int) []map[string]any {
	me.t.Helper()
	var frames []json.RawMessage
	require.Eventually(me.t, func() bool {
		frames = pending(me.t, me.th, id)
		return len(frames) == n
	}, 5*time.Second, 10*time.Millisecond, "待答卡片数")
	out := make([]map[string]any, len(frames))
	for i, f := range frames {
		require.NoError(me.t, json.Unmarshal(f, &out[i]))
	}
	return out
}

// request_mcp_authorization：找不到、非 OAuth、已授权三种直接返回，不挂卡片；未授权时挂卡片，帧的 oryn 里带 mcpKey 与 serverUrl。
func TestMcpAuthorizationCardRequest(t *testing.T) {
	me := newMcpCardEnv(t)
	asst := me.assistant()

	_, errText := me.requestAuth(asst, map[string]any{"server": "nope"})
	assert.True(t, strings.HasPrefix(errText, CodeNotFound+":"), errText)
	_, errText = me.requestAuth(asst, map[string]any{"server": "static"})
	assert.True(t, strings.HasPrefix(errText, CodeNotOAuth+":"), errText)
	_, errText = me.requestAuth(asst, map[string]any{"server": "linear", "project": "no-such-project"})
	assert.True(t, strings.HasPrefix(errText, CodeNotFound+":"), errText)

	me.fa.set(mcpauth.Credential{Key: me.notion, ServerURL: "https://mcp.notion.example/mcp", Status: "ok"})
	got, errText := me.requestAuth(asst, map[string]any{"server": "notion"})
	require.Empty(t, errText)
	assert.Equal(t, map[string]any{"status": "authorized", "server": "notion", "serverUrl": "https://mcp.notion.example/mcp"}, got)
	assert.Empty(t, pending(t, me.th, asst.ID), "已授权不挂卡片")

	// 按 URL（另一种写法）也能找到
	got, errText = me.requestAuth(asst, map[string]any{"server": "HTTPS://mcp.linear.app:443/mcp/"})
	require.Empty(t, errText)
	assert.Equal(t, "awaiting_owner", got["status"])
	id, _ := got["confirmationId"].(string)
	require.NotEmpty(t, id)
	assert.Equal(t, confirmPending, me.state(id))

	f := me.cardFrames(asst.ID, 1)[0]
	assert.Equal(t, "confirm", f["method"])
	assert.Equal(t, id, f["id"])
	assert.Equal(t, map[string]any{
		"action": ToolRequestMCPAuthorization, "targetLabel": "linear",
		"mcpKey": me.linear, "serverUrl": "https://mcp.linear.app/mcp",
	}, f["oryn"])
	row, err := me.st.Q.GetAssistantConfirmation(me.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, ToolRequestMCPAuthorization, row.Action)
	assert.Equal(t, me.linear, row.Target)
}

// 控制面授权完成（MCPAuthorized）只收起该服务器的待答卡片并投递结果，别的服务器的卡片不动；
// 「我已完成」在未授权时 failed: not_authorized，授权后 approved；「取消」rejected。
func TestMcpAuthorizationCardOutcomes(t *testing.T) {
	me := newMcpCardEnv(t)
	asst := me.assistant()

	lin, errText := me.requestAuth(asst, map[string]any{"server": "linear"})
	require.Empty(t, errText)
	linID := lin["confirmationId"].(string)
	not, errText := me.requestAuth(asst, map[string]any{"server": "notion"})
	require.Empty(t, errText)
	notID := not["confirmationId"].(string)
	me.cardFrames(asst.ID, 2)

	me.fa.set(mcpauth.Credential{Key: me.linear, ServerURL: "https://mcp.linear.app/mcp", Status: "ok"})
	me.c.MCPAuthorized(me.ctx, me.linear)
	assert.Equal(t, "[Oryn confirmation · automatic] "+ToolRequestMCPAuthorization+" "+me.linear+": authorized by the owner.\nSubject: \"linear\"", me.result())
	assert.Equal(t, confirmApproved, me.state(linID))
	assert.Equal(t, confirmPending, me.state(notID), "别的服务器的卡片不动")
	left := me.cardFrames(asst.ID, 1)
	assert.Equal(t, notID, left[0]["id"])
	me.c.MCPAuthorized(me.ctx, me.linear)
	select {
	case s := <-me.results:
		t.Fatalf("已答的卡片不再投递：%s", s)
	default:
	}

	// 「我已完成」但控制面里仍未授权
	require.NoError(t, me.th.UIResponse(me.ctx, asst.ID, answer(notID, true)))
	res := me.result()
	assert.True(t, strings.HasPrefix(res, "[Oryn confirmation · automatic] "+ToolRequestMCPAuthorization+" "+me.notion+": approved but failed: "+CodeNotAuthorized+"."), res)
	assert.Equal(t, confirmFailed, me.state(notID))

	// 授权已完成（钩子还没到）时点「我已完成」照常成功
	again, errText := me.requestAuth(asst, map[string]any{"server": "notion"})
	require.Empty(t, errText)
	againID := again["confirmationId"].(string)
	me.fa.set(mcpauth.Credential{Key: me.notion, ServerURL: "https://mcp.notion.example/mcp", Status: "ok"})
	require.NoError(t, me.th.UIResponse(me.ctx, asst.ID, answer(againID, true)))
	assert.Equal(t, "[Oryn confirmation · automatic] "+ToolRequestMCPAuthorization+" "+me.notion+": approved and done.\nSubject: \"notion\"", me.result())
	assert.Equal(t, confirmApproved, me.state(againID))

	// 「取消」
	me.fa.set(mcpauth.Credential{Key: me.notion, ServerURL: "https://mcp.notion.example/mcp", Status: "reauth"})
	cancel, errText := me.requestAuth(asst, map[string]any{"server": "notion"})
	require.Empty(t, errText)
	cancelID := cancel["confirmationId"].(string)
	require.NoError(t, me.th.UIResponse(me.ctx, asst.ID, answer(cancelID, false)))
	assert.Equal(t, "[Oryn confirmation · automatic] "+ToolRequestMCPAuthorization+" "+me.notion+": rejected by the owner.\nSubject: \"notion\"", me.result())
	assert.Equal(t, confirmRejected, me.state(cancelID))
	assert.Empty(t, pending(t, me.th, asst.ID))
}
