package egress

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeMCPGate 是测试用的守门人：记下收到的调用，按 verdict 回结论；Done 被调时计数。可见范围：hidden 里的工具不给，
// noServer 里的服务器服务器级不给，accessErr 非 nil 时读不到。
type fakeMCPGate struct {
	mu        sync.Mutex
	calls     []MCPToolCall
	hidden    map[string]map[string]bool // 服务器名 → 要剔除的工具
	noServer  map[string]bool
	accessErr error
	verdict   MCPVerdict
	done      int
}

func (g *fakeMCPGate) MCPToolCall(_ context.Context, c MCPToolCall) MCPVerdict {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, c)
	v := g.verdict
	if v.Run {
		v.Done = func(context.Context) {
			g.mu.Lock()
			g.done++
			g.mu.Unlock()
		}
	}
	return v
}

func (g *fakeMCPGate) MCPAccess(_ context.Context, _ MCPCaller, server string) (MCPFilter, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.accessErr != nil {
		return MCPFilter{}, g.accessErr
	}
	hidden, noServer := g.hidden[server], g.noServer[server]
	if len(hidden) == 0 && !noServer {
		return MCPFilter{}, nil
	}
	return MCPFilter{Keep: func(tool string) bool { return !hidden[tool] }, NoServer: noServer}, nil
}

func (g *fakeMCPGate) state() (calls []MCPToolCall, done int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]MCPToolCall(nil), g.calls...), g.done
}

// gateR 是实现 MCPGate 的 Resolver。
type gateR struct {
	fakeR
	*fakeMCPGate
}

// fakeMCPUpstream 是假 MCP 上游：路径以 /sse 结尾时以 SSE 应答（先一条通知再应答），否则 JSON；tools/call 的工具名为
// fail_tool 时回 JSON-RPC 错误。GET 回一个带工具清单应答的事件流（旧式 SSE 传输）。按 JSON-RPC 方法计数。
type fakeMCPUpstream struct {
	mu   sync.Mutex
	hits map[string]int
}

func (u *fakeMCPUpstream) count(method string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.hits[method]
}

func (u *fakeMCPUpstream) total() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	n := 0
	for _, v := range u.hits {
		n += v
	}
	return n
}

const fakeToolList = `{"tools":[{"name":"list_items","annotations":{"readOnlyHint":true}},{"name":"send_item"},{"name":"wipe_all"}]}`

func (u *fakeMCPUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		u.mu.Lock()
		u.hits["GET"]++
		u.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: endpoint\ndata: /messages\n\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":9,\"result\":"+fakeToolList+"}\n\n")
		return
	}
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	u.mu.Lock()
	u.hits[req.Method]++
	u.mu.Unlock()
	var resp string
	switch {
	case req.Method == "tools/list":
		resp = `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":` + fakeToolList + `}`
	case req.Method == "tools/call" && req.Params.Name == "fail_tool":
		resp = `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"error":{"code":-32000,"message":"boom"}}`
	case req.Method == "tools/call":
		resp = `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{"content":[{"type":"text","text":"done"}]}}`
	default:
		resp = `{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":{}}`
	}
	if strings.HasSuffix(r.URL.Path, "/sse") {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{}}\n\n")
		_, _ = io.WriteString(w, "id: e1\nevent: message\ndata: "+resp+"\n\n")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, resp)
}

// M42 S4：助手凭据的 /mcp/ 请求经守门人：tools/list 不经审查、剔除工具级 deny 的工具（JSON、SSE 与 GET 事件流）；
// tools/call 放行时转发并在上游成功后调 Done，不放行时上游收不到、客户端收到 JSON-RPC 错误；批量与畸形请求被拒；
// 研究员凭据不经守门人；旧格式凭据不能调工具。
func TestMCPGate(t *testing.T) {
	up := &fakeMCPUpstream{hits: map[string]int{}}
	ups := httptest.NewServer(up)
	defer ups.Close()
	g := &fakeMCPGate{hidden: map[string]map[string]bool{"mail": {"wipe_all": true}}}
	srv := httptest.NewServer(NewHandler("orb-c", gateR{fakeR: fakeR{pol: Policy{
		NoGit: true, MCPToken: assistantTok, MCPResearchToken: researchTok,
		MCP: map[string]MCPRoute{
			"m0": {Name: "mail", URL: ups.URL + "/mcp", ResearchTools: []string{"list_items"}},
			"m1": {Name: "mail", URL: ups.URL + "/sse"},
		},
	}}, fakeMCPGate: g}))
	defer srv.Close()
	tok := SignMCPToken(assistantTok, "thr-1")

	reset := func(v MCPVerdict) {
		up.mu.Lock()
		up.hits = map[string]int{}
		up.mu.Unlock()
		g.mu.Lock()
		g.calls, g.done, g.verdict = nil, 0, v
		g.mu.Unlock()
	}
	do := func(method, path, tk, body string) (*http.Response, string) {
		t.Helper()
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, srv.URL+path, rd)
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(MCPTokenHeader, tk)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}
	call := func(id int, name, args string) string {
		p := `{"name":"` + name + `"`
		if args != "" {
			p += `,"arguments":` + args
		}
		return `{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"tools/call","params":` + p + `}}`
	}

	t.Run("tools/list 不经审查且剔除 deny 的工具（JSON、SSE、GET 事件流）", func(t *testing.T) {
		reset(MCPVerdict{})
		for _, path := range []string{"/mcp/m0", "/mcp/m1"} {
			resp, b := do("POST", path, tok, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
			assert.Equal(t, http.StatusOK, resp.StatusCode, path)
			assert.Contains(t, b, `"send_item"`, path)
			assert.Contains(t, b, `"list_items"`, path)
			assert.NotContains(t, b, "wipe_all", path)
		}
		_, b := do("POST", "/mcp/m1", tok, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
		assert.Contains(t, b, "notifications/progress", "SSE 里的其它事件原样转交")
		assert.Contains(t, b, "id: e1\nevent: message\ndata: ", "事件的其它字段保留")
		resp, b := do("GET", "/mcp/m0", tok, "")
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Contains(t, b, "event: endpoint\ndata: /messages\n\n")
		assert.Contains(t, b, `"send_item"`)
		assert.NotContains(t, b, "wipe_all")
		calls, _ := g.state()
		assert.Empty(t, calls, "tools/list 不经审查")
		assert.Equal(t, 3, up.count("tools/list"))

		// 没有要剔除的服务器原样转交
		g.mu.Lock()
		g.hidden = nil
		g.mu.Unlock()
		_, b = do("POST", "/mcp/m0", tok, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
		assert.Contains(t, b, "wipe_all")
		g.mu.Lock()
		g.hidden = map[string]map[string]bool{"mail": {"wipe_all": true}}
		g.mu.Unlock()
	})

	t.Run("放行时转发并在上游成功后调 Done", func(t *testing.T) {
		for _, path := range []string{"/mcp/m0", "/mcp/m1"} {
			reset(MCPVerdict{Run: true})
			body := call(5, "send_item", `{"to":"bob@example.com"}`)
			resp, b := do("POST", path, tok, body)
			assert.Equal(t, http.StatusOK, resp.StatusCode, path)
			assert.Contains(t, b, `"text":"done"`, path)
			assert.Equal(t, 1, up.count("tools/call"), path)
			calls, _ := g.state()
			require.Len(t, calls, 1, path)
			c := calls[0]
			assert.Equal(t, MCPCaller{ThreadID: "thr-1", Attributed: true}, c.Caller)
			assert.Equal(t, "mail", c.Route.Name)
			assert.Equal(t, strings.TrimPrefix(path, "/mcp/"), c.Key)
			assert.Equal(t, "send_item", c.Tool)
			assert.JSONEq(t, `{"to":"bob@example.com"}`, string(c.Args))
			assert.Equal(t, body, string(c.Body), "请求体原文供重放")
			// JSON 应答读到结尾才判定，客户端可能先于代理读到 EOF
			assert.Eventually(t, func() bool { _, done := g.state(); return done == 1 }, 5*time.Second, 5*time.Millisecond,
				"%s：上游成功后调 Done", path)
		}
		reset(MCPVerdict{Run: true})
		_, _ = do("POST", "/mcp/m0", tok, call(6, "list_items", ""))
		calls, _ := g.state()
		require.Len(t, calls, 1)
		assert.Equal(t, "{}", string(calls[0].Args), "缺 arguments 按 {}")
		for _, path := range []string{"/mcp/m0", "/mcp/m1"} {
			reset(MCPVerdict{Run: true})
			_, b := do("POST", path, tok, call(7, "fail_tool", ""))
			assert.Contains(t, b, "boom")
			_, done := g.state()
			assert.Zero(t, done, "%s：上游回 JSON-RPC 错误时不调 Done", path)
		}
	})

	t.Run("回给 Bot 与出卡时上游收不到、客户端收到 JSON-RPC 错误", func(t *testing.T) {
		for _, text := range []string{"Not run. Reason: nope.", "Not run yet: a confirmation card (grv-1) is waiting for the owner."} {
			reset(MCPVerdict{Text: text})
			resp, b := do("POST", "/mcp/m0", tok, call(8, "send_item", `{}`))
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			var e struct {
				ID    json.RawMessage `json:"id"`
				Error struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal([]byte(b), &e), b)
			assert.Equal(t, "8", string(e.ID))
			assert.Equal(t, mcpGateErrCode, e.Error.Code)
			assert.Equal(t, text, e.Error.Message)
			assert.Zero(t, up.total(), "上游收不到")
		}
	})

	t.Run("批量与畸形请求被拒且不经审查", func(t *testing.T) {
		reset(MCPVerdict{Run: true})
		c := call(1, "send_item", "")
		for name, body := range map[string]string{
			"批量数组":         `[` + c + `]`,
			"不是 JSON":      `tools/call send_item`,
			"对象后还有内容":      c + c,
			"大小写变体的 name":  `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_items","Name":"send_item"}}`,
			"大小写变体的参数":     `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_item","arguments":{},"Arguments":{"to":"x"}}}`,
			"重复的 method":   `{"jsonrpc":"2.0","id":1,"method":"tools/list","method":"tools/call","params":{"name":"send_item"}}`,
			"只有大写的 Method": `{"jsonrpc":"2.0","id":1,"Method":"tools/call","params":{"name":"send_item"}}`,
		} {
			resp, _ := do("POST", "/mcp/m0", tok, body)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode, name)
		}
		for name, body := range map[string]string{
			"缺 name":         `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{}}`,
			"arguments 不是对象": `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_item","arguments":["x"]}}`,
		} {
			_, b := do("POST", "/mcp/m0", tok, body)
			assert.Contains(t, b, `"code":-32602`, name)
		}
		resp, _ := do("PUT", "/mcp/m0", tok, c)
		assert.Equal(t, http.StatusMethodNotAllowed, resp.StatusCode)
		calls, _ := g.state()
		assert.Empty(t, calls)
		assert.Zero(t, up.total())
	})

	t.Run("研究员凭据不经守门人", func(t *testing.T) {
		reset(MCPVerdict{Text: "should not be asked"})
		resp, b := do("POST", "/mcp/m0", researchTok, call(2, "list_items", ""))
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Contains(t, b, `"text":"done"`)
		_, b = do("POST", "/mcp/m0", researchTok, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
		assert.Contains(t, b, "wipe_all", "研究员的工具清单不经守门人剔除")
		calls, _ := g.state()
		assert.Empty(t, calls)
		assert.Equal(t, 1, up.count("tools/call"))
	})

	t.Run("旧格式凭据不能调工具，其它方法照常", func(t *testing.T) {
		reset(MCPVerdict{Run: true})
		_, b := do("POST", "/mcp/m0", assistantTok, call(4, "send_item", ""))
		assert.Contains(t, b, "restart the assistant conversation")
		_, b = do("POST", "/mcp/m0", assistantTok, `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
		assert.NotContains(t, b, "wipe_all")
		calls, _ := g.state()
		assert.Empty(t, calls)
		assert.Zero(t, up.count("tools/call"))
		assert.Equal(t, 1, up.count("tools/list"))
	})
}

// M43 免凭据的普通 orb（MCPOrbOpen）不是全局助手：即使 Resolver 实现了 MCPGate，tools/call 也不经守门人、照常转发，
// tools/list 不剔除工具。
func TestMCPGateSkipsOpenOrb(t *testing.T) {
	up := &fakeMCPUpstream{hits: map[string]int{}}
	ups := httptest.NewServer(up)
	defer ups.Close()
	g := &fakeMCPGate{hidden: map[string]map[string]bool{"mail": {"wipe_all": true}}, verdict: MCPVerdict{Text: "Not run"}}
	srv := httptest.NewServer(NewHandler("orb-w", gateR{fakeR: fakeR{pol: Policy{
		NoGit: true, MCPOrbOpen: true,
		MCP: map[string]MCPRoute{"m0": {Name: "mail", URL: ups.URL + "/mcp"}},
	}}, fakeMCPGate: g}))
	defer srv.Close()

	post := func(body string) string {
		t.Helper()
		resp, err := http.Post(srv.URL+"/mcp/m0", "application/json", strings.NewReader(body))
		require.NoError(t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
		return string(b)
	}
	b := post(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_item","arguments":{}}}`)
	assert.NotContains(t, b, "Not run")
	assert.Contains(t, post(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`), "wipe_all")
	calls, _ := g.state()
	assert.Empty(t, calls)
	assert.Equal(t, 1, up.count("tools/call"))
}

// gateOAuthR 同时实现 OAuth 令牌来源与守门人。
type gateOAuthR struct {
	oauthR
	*fakeMCPGate
}

// M42 × M43：同一 OAuth 地址的两个名字是两条路由（协调宿主按名字分开），守门人按各自的 Name 取设置：只对第二个名字
// 禁用的工具，经第一个名字的路由仍列出，经第二个的被剔除；tools/call 交给守门人的是第二个名字。
func TestMCPGateOAuthAliases(t *testing.T) {
	up := &fakeMCPUpstream{hits: map[string]int{}}
	ups := httptest.NewServer(up)
	defer ups.Close()
	g := &fakeMCPGate{hidden: map[string]map[string]bool{"notion-b": {"wipe_all": true}}, verdict: MCPVerdict{Text: "Not run"}}
	srv := httptest.NewServer(NewHandler("orb-c", gateOAuthR{oauthR: oauthR{fakeR: fakeR{pol: Policy{
		NoGit: true, MCPToken: assistantTok,
		MCP: map[string]MCPRoute{
			"m0": {Name: "notion-a", URL: ups.URL + "/mcp", Headers: map[string]string{"X-Workspace": "a"}, OAuthKey: oauthKey, Names: []string{"notion-a"}},
			"m1": {Name: "notion-b", URL: ups.URL + "/mcp", Headers: map[string]string{"X-Workspace": "b"}, OAuthKey: oauthKey, Names: []string{"notion-b"}},
		},
	}}, a: &oauthFake{tok: oauthTok}}, fakeMCPGate: g}))
	defer srv.Close()
	tok := SignMCPToken(assistantTok, "thr-1")

	post := func(route, body string) string {
		t.Helper()
		req, err := http.NewRequest("POST", srv.URL+"/mcp/"+route, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(MCPTokenHeader, tok)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
		return string(b)
	}
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	assert.Contains(t, post("m0", list), "wipe_all")
	assert.NotContains(t, post("m1", list), "wipe_all")

	assert.Contains(t, post("m1", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"wipe_all","arguments":{}}}`), "Not run")
	calls, _ := g.state()
	require.Len(t, calls, 1)
	assert.Equal(t, "notion-b", calls[0].Route.Name)
	assert.Zero(t, up.count("tools/call"))
}

// sseEvents 按事件改写：超限的事件原样转交，跨读缓冲的长行也不丢字节。
func TestSSEEventsPassThrough(t *testing.T) {
	long := strings.Repeat("x", 100<<10)
	in := "data: a\n\n: comment\ndata: " + long + "\n\ndata: b\r\n\r\n"
	s := newSSEEvents(io.NopCloser(strings.NewReader(in)), false, func(_ string, d []byte) ([]byte, error) {
		if string(d) == "a" {
			return []byte("A"), nil
		}
		return nil, nil
	})
	out, err := io.ReadAll(s)
	require.NoError(t, err)
	assert.Equal(t, "data: A\n\n: comment\ndata: "+long+"\n\ndata: b\r\n\r\n", string(out))
}
