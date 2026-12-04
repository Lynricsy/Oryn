package agentcfg

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// M19 1.2：全局 mcp.json 的解析规则逐条。
func TestParseMCP(t *testing.T) {
	got, err := ParseMCP(nil, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
	_, err = ParseMCP([]byte("{"), nil)
	require.Error(t, err)

	content := []byte(`{
	  "mcpServers": {
	    "zeta": {"type": "http", "url": "https://z.example.com/mcp", "headers": {"Authorization": "Bearer ${TOKEN}", "X-Team": "${TEAM:-core}"}},
	    "alpha": {"url": "https://a.example.com/mcp"},
	    "sse": {"type": "sse", "url": "http://10.0.0.5:9000/sse"},
	    "local": {"command": "npx", "args": ["x"]},
	    "off": {"type": "http", "url": "https://off.example.com", "enabled": false},
	    "hidden": {"type": "http", "url": "https://hidden.example.com"},
	    "oauthy": {"type": "http", "url": "https://o.example.com", "oauth": {"clientId": "x"}},
	    "authy": {"type": "http", "url": "https://o.example.com", "auth": {"type": "apikey"}},
	    "cmd": {"type": "http", "url": "https://c.example.com", "headers": {"Authorization": "!pass show x"}},
	    "unset": {"type": "http", "url": "https://u.example.com", "headers": {"Authorization": "Bearer ${MISSING}"}},
	    "badurl": {"type": "http", "url": "ftp://x"},
	    "nohost": {"type": "http", "url": "https:///path"}
	  },
	  "disabledServers": ["hidden"]
	}`)
	got, err = ParseMCP(content, map[string]string{"TOKEN": "s3cret"})
	require.NoError(t, err)
	byName := map[string]MCPServer{}
	var names []string
	for _, s := range got {
		byName[s.Name] = s
		names = append(names, s.Name)
	}
	assert.Equal(t, []string{"alpha", "authy", "badurl", "cmd", "local", "nohost", "oauthy", "sse", "unset", "zeta"}, names, "按名字排序，停用与 disabledServers 里的不列")

	z := byName["zeta"]
	assert.True(t, z.Usable)
	assert.Equal(t, MCPTransportHTTP, z.Transport)
	assert.Equal(t, map[string]string{"Authorization": "Bearer s3cret", "X-Team": "core"}, z.Headers, "环境变量与默认值展开")
	assert.Equal(t, MCPServer{Name: "alpha", Transport: MCPTransportHTTP, URL: "https://a.example.com/mcp", Headers: map[string]string{}, Usable: true}, byName["alpha"], "缺省 type 但有 url 按 http")
	assert.True(t, byName["sse"].Usable)
	assert.Equal(t, MCPTransportSSE, byName["sse"].Transport)

	for name, reason := range map[string]string{
		"local": MCPReasonStdio, "oauthy": MCPReasonOAuth, "authy": MCPReasonOAuth, "cmd": MCPReasonCommandHeader,
		"unset": MCPReasonUnresolvedEnv, "badurl": MCPReasonInvalidURL, "nohost": MCPReasonInvalidURL,
	} {
		s := byName[name]
		assert.False(t, s.Usable, name)
		assert.Equal(t, reason, s.Reason, name)
		assert.Nil(t, s.Headers, "不可用的服务器不带头："+name)
	}
	assert.Equal(t, MCPTransportStdio, byName["local"].Transport)
}

// M42：同一服务器的不同写法得到同一个规范 URL 与路由键；查询串不同则键不同。
func TestMCPCanonical(t *testing.T) {
	want := "https://mcp.example.com/v1/mcp"
	for _, raw := range []string{
		"https://mcp.example.com/v1/mcp",
		"HTTPS://MCP.Example.com:443/v1/mcp/",
		"https://mcp.example.com/v1/mcp#frag",
		" https://mcp.example.com/v1/mcp// ",
	} {
		got, err := MCPCanonical(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, got, raw)
	}
	got, err := MCPCanonical("http://127.0.0.1:8080/")
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:8080", got)
	got, err = MCPCanonical("http://[::1]:80/mcp")
	require.NoError(t, err)
	assert.Equal(t, "http://[::1]/mcp", got)
	for _, bad := range []string{"", "ftp://x/y", "https://", "mcp.example.com/x", "https://u:p@mcp.example.com/"} {
		_, err := MCPCanonical(bad)
		assert.Error(t, err, bad)
	}
}

func TestMCPRouteKey(t *testing.T) {
	a, _ := MCPCanonical("https://MCP.example.com/mcp/")
	b, _ := MCPCanonical("https://mcp.example.com:443/mcp")
	c, _ := MCPCanonical("https://mcp.example.com/mcp?team=x")
	assert.Equal(t, MCPRouteKey(a), MCPRouteKey(b))
	assert.NotEqual(t, MCPRouteKey(a), MCPRouteKey(c))
	assert.Regexp(t, `^o[0-9a-f]{16}$`, MCPRouteKey(a))
}
