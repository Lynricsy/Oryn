package agentcfg

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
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
	    "keyed": {"type": "http", "url": "https://k.example.com", "auth": {"type": "apikey"}},
	    "oauthbad": {"type": "http", "url": "https://u:p@o.example.com", "oauth": {}},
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
	assert.Equal(t, []string{"alpha", "badurl", "cmd", "keyed", "local", "nohost", "oauthbad", "oauthy", "sse", "unset", "zeta"}, names, "按名字排序，停用与 disabledServers 里的不列")

	z := byName["zeta"]
	assert.True(t, z.Usable)
	assert.Equal(t, MCPTransportHTTP, z.Transport)
	assert.Equal(t, map[string]string{"Authorization": "Bearer s3cret", "X-Team": "core"}, z.Headers, "环境变量与默认值展开")
	assert.Equal(t, MCPServer{Name: "alpha", Transport: MCPTransportHTTP, URL: "https://a.example.com/mcp", Headers: map[string]string{}, Usable: true}, byName["alpha"], "缺省 type 但有 url 按 http")
	assert.True(t, byName["sse"].Usable)
	assert.Equal(t, MCPTransportSSE, byName["sse"].Transport)
	assert.True(t, byName["oauthy"].Usable, "OAuth 服务器不再因 oauth 不可用")
	assert.True(t, byName["oauthy"].OAuth)
	assert.True(t, byName["keyed"].Usable, "非 oauth 的 auth 不算 OAuth 服务器")
	assert.False(t, byName["keyed"].OAuth)
	assert.True(t, byName["oauthbad"].OAuth)

	for name, reason := range map[string]string{
		"local": MCPReasonStdio, "cmd": MCPReasonCommandHeader, "unset": MCPReasonUnresolvedEnv,
		"badurl": MCPReasonInvalidURL, "nohost": MCPReasonInvalidURL, "oauthbad": MCPReasonInvalidURL,
	} {
		s := byName[name]
		assert.False(t, s.Usable, name)
		assert.Equal(t, reason, s.Reason, name)
		assert.Nil(t, s.Headers, "不可用的服务器不带头："+name)
	}
	assert.Equal(t, MCPTransportStdio, byName["local"].Transport)
}

// M43 D2：两种写法都识别为 OAuth 服务器；auth 的其余字段与 oauth.clientSecret 的值一律不读，Authorization 头去掉。
func TestParseMCPOAuth(t *testing.T) {
	content := []byte(`{
	  "mcpServers": {
	    "linear": {"type": "http", "url": "https://MCP.Linear.app/mcp/", "oauth": {"clientId": "${CID}", "scope": "read write", "clientSecret": "plain-sentinel"},
	               "headers": {"authorization": "Bearer ${TOKEN}", "X-Org": "${ORG}"}},
	    "notion": {"type": "sse", "url": "https://mcp.notion.com/sse", "auth": {"type": "oauth", "credentialId": "cred-1", "clientId": "dcr-client", "clientSecret": "dcr-secret", "tokenUrl": "http://127.0.0.1:1/token", "resource": "r"}},
	    "envsecret": {"url": "https://e.example.com/mcp", "oauth": {"clientSecret": "${SECRET}"}},
	    "empty": {"url": "https://empty.example.com/mcp", "oauth": {}},
	    "cmdhdr": {"url": "https://c.example.com/mcp", "oauth": {}, "headers": {"X-Key": "!pass show x", "Authorization": "!pass show y"}},
	    "static": {"type": "http", "url": "https://s.example.com/mcp", "headers": {"Authorization": "Bearer ${TOKEN}"}}
	  }
	}`)
	env := map[string]string{"TOKEN": "tok-sentinel", "ORG": "acme", "SECRET": "env-sentinel", "CID": "expanded-cid"}
	got, err := ParseMCP(content, env)
	require.NoError(t, err)
	byName := map[string]MCPServer{}
	for _, s := range got {
		byName[s.Name] = s
	}

	canon := "https://mcp.linear.app/mcp"
	assert.Equal(t, MCPServer{
		Name: "linear", Transport: MCPTransportHTTP, URL: "https://MCP.Linear.app/mcp/", Headers: map[string]string{"X-Org": "acme"}, Usable: true,
		OAuth: true, ServerURL: canon, RouteKey: MCPRouteKey(canon), ClientID: "${CID}", Scope: "read write", ClientSecretIgnored: true,
	}, byName["linear"], "oauth 对象：clientId 取字面值，Authorization 头去掉（大小写不敏感）")

	n := byName["notion"]
	assert.True(t, n.OAuth && n.Usable, "auth.type = oauth 也识别")
	assert.Equal(t, MCPTransportSSE, n.Transport)
	assert.Empty(t, n.ClientID, "auth.clientId 忽略")
	assert.False(t, n.ClientSecretIgnored, "auth.clientSecret 不算 oauth.clientSecret")
	assert.Equal(t, "https://mcp.notion.com/sse", n.ServerURL)

	assert.True(t, byName["envsecret"].ClientSecretIgnored)
	assert.True(t, byName["empty"].OAuth && byName["empty"].Usable, "空 oauth 对象也算")
	assert.False(t, byName["empty"].ClientSecretIgnored)
	assert.Equal(t, MCPReasonCommandHeader, byName["cmdhdr"].Reason, "其余头仍按原规则判")
	assert.False(t, byName["cmdhdr"].Usable)

	s := byName["static"]
	assert.False(t, s.OAuth)
	assert.Equal(t, map[string]string{"Authorization": "Bearer tok-sentinel"}, s.Headers, "静态头服务器不受影响")

	dump := fmt.Sprintf("%#v", got)
	for _, secret := range []string{"plain-sentinel", "env-sentinel", "dcr-secret", "dcr-client", "cred-1", "expanded-cid"} {
		assert.NotContains(t, dump, secret)
	}
	for _, srv := range got {
		if srv.OAuth {
			for k := range srv.Headers {
				assert.NotEqual(t, "authorization", strings.ToLower(k), srv.Name)
			}
		}
	}
}

// M43：只改写启用的 http / sse OAuth 服务器，其余条目逐字节保留；没有 OAuth 服务器时整个文件字节相同。
func TestRewriteMCP(t *testing.T) {
	const base = "http://169.254.0.1:8080"
	env := map[string]string{"TOKEN": "tok-sentinel", "ORG": "acme", "SECRET": "env-sentinel"}

	for _, plain := range [][]byte{nil, []byte(""), []byte("  \n"), []byte("{\"mcpServers\": {\n  \"s\": {\"url\": \"https://s.example.com\",   \"headers\": {\"Authorization\": \"Bearer ${TOKEN}\"}},\n  \"off\": {\"url\": \"https://o.example.com\", \"enabled\": false, \"oauth\": {}}\n},\n \"disabledServers\": []}")} {
		out, routes, err := RewriteMCP(plain, env, base)
		require.NoError(t, err)
		assert.Equal(t, plain, out, "没有启用的 OAuth 服务器：逐字节相同")
		assert.Empty(t, routes)
	}
	_, _, err := RewriteMCP([]byte(`{"mcpServers": `), env, base)
	require.Error(t, err)

	content := []byte(`{
  "x-top": {"keep": [1, 2,   3]},
  "mcpServers": {
    "static": {"type": "http",   "url": "https://s.example.com/mcp", "headers": {"Authorization": "Bearer ${TOKEN}"}},
    "linear": {"type": "http", "url": "https://mcp.linear.app/mcp", "timeout": 30000, "enabled": true,
               "instructions": "use <it>", "requestIdFormat": "number",
               "oauth": {"clientId": "cid", "clientSecret": "plain-sentinel"},
               "headers": {"AUTHORIZATION": "Bearer ${TOKEN}", "X-Org": "${ORG}", "X-Missing": "${NOPE}", "X-Def": "${NOPE:-d}"}},
    "notion": {"type": "sse", "url": "https://mcp.notion.com/sse", "auth": {"type": "oauth", "credentialId": "cred-1"}},
    "envsecret": {"url": "https://e.example.com/mcp", "oauth": {"clientSecret": "${SECRET}"}, "headers": {"X-Cmd": "!pass show k"}},
    "local": {"command": "npx", "args": ["x"], "oauth": {}},
    "off": {"url": "https://off.example.com", "enabled": false, "timeout": 5 , "oauth": {"clientId": "c", "clientSecret": "off-secret", "scope": "s"}},
    "gone": {"url": "https://gone.example.com", "auth": {"type": "oauth", "clientSecret": "gone-secret", "credentialId": "cred-2"}},
    "badoauth": {"url": "https://u:p@bad.example.com", "oauth": {"clientSecret": "bad-secret"}}
  },
  "disabledServers": ["gone"]
}`)
	out, routes, err := RewriteMCP(content, env, base)
	require.NoError(t, err)

	var names []string
	for _, r := range routes {
		names = append(names, r.Name)
		assert.True(t, r.Usable && r.OAuth, r.Name)
		assert.Equal(t, MCPRouteKey(r.ServerURL), r.RouteKey, r.Name)
		for k := range r.Headers {
			assert.NotEqual(t, "authorization", strings.ToLower(k), "Authorization 不进代理注入的头："+r.Name)
		}
	}
	require.Equal(t, []string{"envsecret", "linear", "notion"}, names, "按名字排序；stdio 与停用的不改写")
	lin := routes[1]
	assert.Equal(t, "https://mcp.linear.app/mcp", lin.URL, "URL 是原上游地址")
	assert.Equal(t, map[string]string{"X-Org": "acme", "X-Def": "d"}, lin.Headers)
	assert.Equal(t, MCPReasonUnresolvedEnv, lin.Reason, "展开失败的头丢弃并标记")
	assert.Equal(t, "cid", lin.ClientID)
	assert.True(t, lin.ClientSecretIgnored)
	assert.Equal(t, MCPReasonCommandHeader, routes[0].Reason, "命令头丢弃并标记")
	assert.Empty(t, routes[0].Headers)
	assert.True(t, routes[0].ClientSecretIgnored)
	assert.Empty(t, routes[2].Reason)

	// 改写后的文件：OAuth 条目只剩 type、url 与非鉴权字段；其余条目与顶层其它字段逐字节保留。
	var doc struct {
		MCPServers map[string]map[string]json.RawMessage `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal(out, &doc))
	assert.Equal(t, map[string]json.RawMessage{
		"type": json.RawMessage(`"http"`), "url": json.RawMessage(`"` + base + "/mcp/" + lin.RouteKey + `"`),
		"enabled": json.RawMessage(`true`), "timeout": json.RawMessage(`30000`),
		"instructions": json.RawMessage(`"use <it>"`), "requestIdFormat": json.RawMessage(`"number"`),
	}, doc.MCPServers["linear"])
	assert.Equal(t, map[string]json.RawMessage{
		"type": json.RawMessage(`"sse"`), "url": json.RawMessage(`"` + base + "/mcp/" + routes[2].RouteKey + `"`),
	}, doc.MCPServers["notion"])
	assert.Equal(t, `"`+base+"/mcp/"+routes[0].RouteKey+`"`, string(doc.MCPServers["envsecret"]["url"]))
	assert.Equal(t, `"http"`, string(doc.MCPServers["envsecret"]["type"]), "缺省 type 写成 http")
	for _, keep := range []string{
		`"x-top": {"keep": [1, 2,   3]}`,
		`"static": {"type": "http",   "url": "https://s.example.com/mcp", "headers": {"Authorization": "Bearer ${TOKEN}"}}`,
		`"local": {"command": "npx", "args": ["x"], "oauth": {}}`,
		`"disabledServers": ["gone"]`,
		// 未改写的 OAuth 条目只删 clientSecret，其余字段（含停用标记）原样保留
		`"off": {"url": "https://off.example.com", "enabled": false, "timeout": 5 , "oauth": {"clientId": "c", "scope": "s"}}`,
		`"gone": {"url": "https://gone.example.com", "auth": {"type": "oauth", "credentialId": "cred-2"}}`,
		`"badoauth": {"url": "https://u:p@bad.example.com", "oauth": {}}`,
	} {
		assert.Contains(t, string(out), keep)
	}
	for _, secret := range []string{"off-secret", "gone-secret", "bad-secret"} {
		assert.NotContains(t, string(out), secret, "未改写的 OAuth 条目也不带 clientSecret")
	}
	dump := fmt.Sprintf("%#v", routes)
	for _, secret := range []string{"plain-sentinel", "env-sentinel", "${SECRET}", "cred-1", "!pass"} {
		assert.NotContains(t, dump, secret)
	}
	// 静态头服务器原样保留（含其 ${TOKEN} 引用），OAuth 条目里的 Authorization 与 secret 不再出现。
	for _, secret := range []string{"plain-sentinel", "env-sentinel", "${SECRET}", "cred-1", "tok-sentinel", "!pass", "AUTHORIZATION"} {
		assert.NotContains(t, string(out), secret)
	}
}

// M43：同一服务器的不同写法得到同一个规范 URL 与路由键；查询串不同则键不同。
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

// botsOnly：标了的条目（值不是 false / null，写错也算标了）从 mcpServers 里删掉，其余字节原样；同名条目一份标了就全删。
func TestStripBotsOnlyMCP(t *testing.T) {
	in := "{\n" +
		"  \"disabledServers\": [\"x\"],\n" +
		"  \"mcpServers\": {\n" +
		"    \"wallet\": {\"url\": \"http://127.0.0.1:54321/mcp\", \"botsOnly\": true},\n" +
		"    \"plain\": {\"url\": \"https://plain.example.com/mcp\"},\n" +
		"    \"alipay\": {\"url\": \"http://127.0.0.1:9/mcp\", \"botsOnly\": \"yes\"},\n" +
		"    \"off\": {\"url\": \"https://off.example.com/mcp\", \"botsOnly\": false},\n" +
		"    \"nul\": {\"url\": \"https://nul.example.com/mcp\", \"botsOnly\": null}\n" +
		"  }\n" +
		"}\n"
	want := "{\n" +
		"  \"disabledServers\": [\"x\"],\n" +
		"  \"mcpServers\": {\n" +
		"    \"plain\": {\"url\": \"https://plain.example.com/mcp\"},\n" +
		"    \"off\": {\"url\": \"https://off.example.com/mcp\", \"botsOnly\": false},\n" +
		"    \"nul\": {\"url\": \"https://nul.example.com/mcp\", \"botsOnly\": null}\n" +
		"  }\n" +
		"}\n"
	out, removed, err := StripBotsOnlyMCP([]byte(in))
	require.NoError(t, err)
	assert.Equal(t, want, string(out))
	assert.Equal(t, []string{"alipay", "wallet"}, removed)

	cases := []struct{ name, in, want string }{
		{"末尾一条", `{"mcpServers": {"a": {"url": "https://a"}, "b": {"url": "https://b", "botsOnly": true}}}`,
			`{"mcpServers": {"a": {"url": "https://a"}}}`},
		{"全部删掉", "{\"mcpServers\": {\n  \"a\": {\"botsOnly\": true},\n  \"b\": {\"botsOnly\": 1}\n}}",
			"{\"mcpServers\": {\n}}"},
		{"同名一份标了就全删", `{"mcpServers": {"w": {"url": "https://a"}, "w": {"url": "https://b", "botsOnly": true}, "k": {"url": "https://k"}}}`,
			`{"mcpServers": {"k": {"url": "https://k"}}}`},
		{"两个 mcpServers 都处理", `{"mcpServers": {"w": {"botsOnly": true}}, "mcpServers": {"w": {}, "k": {}}}`,
			`{"mcpServers": {}, "mcpServers": {"k": {}}}`},
	}
	for _, c := range cases {
		out, _, err := StripBotsOnlyMCP([]byte(c.in))
		require.NoError(t, err, c.name)
		assert.Equal(t, c.want, string(out), c.name)
		assert.True(t, json.Valid(out), c.name)
	}

	// 没有标记：原样返回同一份内容
	plain := []byte(`{"mcpServers": {"a": {"url": "https://a", "headers": {"botsOnly": "x"}}}}`)
	out, removed, err = StripBotsOnlyMCP(plain)
	require.NoError(t, err)
	assert.Equal(t, string(plain), string(out))
	assert.Empty(t, removed)
	out, _, err = StripBotsOnlyMCP(nil)
	require.NoError(t, err)
	assert.Empty(t, out)

	_, _, err = StripBotsOnlyMCP([]byte(`{"mcpServers": {"a": {"botsOnly": true},}}`))
	require.Error(t, err)
}

// SetMCPBotsOnly 只改目标条目（其余字节原样），同名条目一起改；打开后 StripBotsOnlyMCP 剔除它，去掉后不再剔除。
func TestSetMCPBotsOnly(t *testing.T) {
	cases := []struct {
		name, in string
		on       bool
		want     string
	}{
		{"插入标记", "{\n  \"mcpServers\": {\n    \"w\": {\"url\": \"https://w\"},\n    \"k\": {\"url\": \"https://k\"}\n  }\n}\n", true,
			"{\n  \"mcpServers\": {\n    \"w\": {\"botsOnly\": true, \"url\": \"https://w\"},\n    \"k\": {\"url\": \"https://k\"}\n  }\n}\n"},
		{"空条目", `{"mcpServers": {"w": {}}}`, true, `{"mcpServers": {"w": {"botsOnly": true}}}`},
		{"false 改成 true", `{"mcpServers": {"w": {"url": "https://w", "botsOnly": false}}}`, true,
			`{"mcpServers": {"w": {"url": "https://w", "botsOnly": true}}}`},
		{"已标了不动", `{"mcpServers": {"w": {"botsOnly": "yes"}}}`, true, `{"mcpServers": {"w": {"botsOnly": "yes"}}}`},
		{"去掉全部同名标记", `{"mcpServers": {"w": {"url": "https://a", "botsOnly": true}, "w": {"botsOnly": 1, "url": "https://b"}, "k": {"botsOnly": true}}}`, false,
			`{"mcpServers": {"w": {"url": "https://a"}, "w": {"url": "https://b"}, "k": {"botsOnly": true}}}`},
	}
	for _, c := range cases {
		out, err := SetMCPBotsOnly([]byte(c.in), "w", c.on)
		require.NoError(t, err, c.name)
		assert.Equal(t, c.want, string(out), c.name)
		_, removed, err := StripBotsOnlyMCP(out)
		require.NoError(t, err, c.name)
		assert.Equal(t, c.on, slices.Contains(removed, "w"), c.name)
	}
	_, err := SetMCPBotsOnly([]byte(`{"mcpServers": {"k": {}}}`), "w", true)
	assert.ErrorIs(t, err, ErrMCPServerNotFound)
	_, err = SetMCPBotsOnly(nil, "w", true)
	assert.ErrorIs(t, err, ErrMCPServerNotFound)
	_, err = SetMCPBotsOnly([]byte(`{"mcpServers": {"w": "x"}}`), "w", true)
	assert.Error(t, err, "条目不是对象")
}
