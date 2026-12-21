package api_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
)

// managedHome 模拟支付的装饰视图：读 mcp.json 时补进一台 Oryn 托管、只给 Bots 的 link 服务器（原件里没有）。
type managedHome struct{ *agentcfg.Home }

func (h managedHome) Get(p string) ([]byte, agentcfg.FileInfo, error) {
	b, info, err := h.Home.Get(p)
	if p != agentcfg.MCPFile || err != nil {
		return b, info, err
	}
	out, _, err := agentcfg.AddBotsOnlyMCP(b, "link", "http://127.0.0.1:9/mcp")
	return out, info, err
}

// 使用范围接口：workers 改写全局 mcp.json 原件里条目的 botsOnly（其余字节原样）并在列表里反映；Bot 名单整体替换；
// 托管的服务器改 workers → 409 managed，列表标 workersLocked。
func TestMcpServerAccessAPI(t *testing.T) {
	me := newMcpRestEnv(t)
	const raw = `{"mcpServers":{"mail":{"url":"https://mail.example/mcp"},"keep":{"url":"https://keep.example/mcp","headers":{"X-A":"b"}}}}`
	me.putGlobalMCP(raw)
	me.env.coordSvc.SetAgentConfig(managedHome{me.home}, nil)
	put := func(name string, in map[string]any) (int, apigen.McpServerAccess, []byte) {
		t.Helper()
		resp, body := me.do("web", "PUT", "/api/v1/assistant/mcp-servers/"+name+"/access", in)
		var out apigen.McpServerAccess
		if resp.StatusCode == http.StatusOK {
			require.NoError(t, json.Unmarshal(body, &out))
		}
		return resp.StatusCode, out, body
	}
	file := func() string {
		t.Helper()
		b, _, err := me.home.Get(agentcfg.MCPFile)
		require.NoError(t, err)
		return string(b)
	}

	status, out, body := put("mail", map[string]any{"workers": false, "bots": []string{bots.PrimaryID}, "tools": []any{}})
	require.Equal(t, http.StatusOK, status, string(body))
	assert.False(t, out.Workers)
	assert.Equal(t, []apigen.BotID{bots.PrimaryID}, out.Bots)
	assert.Equal(t, `{"mcpServers":{"mail":{"botsOnly": true, "url":"https://mail.example/mcp"},"keep":{"url":"https://keep.example/mcp","headers":{"X-A":"b"}}}}`, file())

	resp, body := me.do("web", "GET", "/api/v1/assistant/mcp-servers", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var list apigen.AssistantMcpServerList
	require.NoError(t, json.Unmarshal(body, &list))
	byName := map[string]apigen.AssistantMcpServer{}
	for _, s := range list.Servers {
		byName[s.Name] = s
	}
	assert.False(t, byName["mail"].Workers)
	assert.Equal(t, []apigen.BotID{bots.PrimaryID}, byName["mail"].Bots)
	assert.True(t, byName["keep"].Workers)
	assert.Nil(t, byName["keep"].Bots)
	assert.Nil(t, byName["keep"].WorkersLocked)
	require.NotNil(t, byName["link"].WorkersLocked)
	assert.True(t, *byName["link"].WorkersLocked)
	assert.False(t, byName["link"].Workers)

	status, out, body = put("mail", map[string]any{"workers": true, "tools": []any{}})
	require.Equal(t, http.StatusOK, status, string(body))
	assert.True(t, out.Workers)
	assert.Nil(t, out.Bots)
	assert.Equal(t, raw, file(), "去掉标记后回到原文")

	status, _, body = put("link", map[string]any{"workers": true, "tools": []any{}})
	assert.Equal(t, http.StatusConflict, status, string(body))
	assert.Equal(t, "managed", mcpErrCode(t, body))
	status, out, body = put("link", map[string]any{"bots": []string{bots.PrimaryID}, "tools": []any{}})
	require.Equal(t, http.StatusOK, status, "托管服务器的 Bot 名单照常可改：%s", body)
	assert.True(t, *out.WorkersLocked)

	status, _, body = put("nope", map[string]any{"tools": []any{}})
	assert.Equal(t, http.StatusNotFound, status, string(body))
}
