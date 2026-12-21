package orbs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// fakeGateHook 是测试用的 MCPGate：记下调用，按 verdict 回结论；Done 被调时计数。
type fakeGateHook struct {
	mu      sync.Mutex
	calls   []MCPGateCall
	verdict egress.MCPVerdict
	denied  map[string]bool
	deniedE error
	// accessThreads 是 MCPAccess 收到的对话 id（旧格式凭据为空串）
	accessThreads []string
	done          int
}

func (f *fakeGateHook) MCPReview(_ context.Context, c MCPGateCall) egress.MCPVerdict {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
	v := f.verdict
	if v.Run {
		v.Done = func(context.Context) { f.mu.Lock(); f.done++; f.mu.Unlock() }
	}
	return v
}

func (f *fakeGateHook) MCPAccess(_ context.Context, threadID, server string) (egress.MCPFilter, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.accessThreads = append(f.accessThreads, threadID)
	if server != "mail" || (len(f.denied) == 0 && f.deniedE == nil) {
		return egress.MCPFilter{}, nil
	}
	if f.deniedE != nil {
		return egress.MCPFilter{}, f.deniedE
	}
	return egress.MCPFilter{Keep: func(tool string) bool { return !f.denied[tool] }}, nil
}

// mcpUpstream 是 Streamable HTTP 的假 MCP 服务器（mcpprobe 与出站代理都能用）：按 JSON-RPC 方法计数，记下最后一次
// tools/call 的参数。
type mcpUpstream struct {
	mu       sync.Mutex
	hits     map[string]int
	lastArgs string
	auth     string
}

func newMCPUpstream() *mcpUpstream { return &mcpUpstream{hits: map[string]int{}} }

func (u *mcpUpstream) count(m string) int { u.mu.Lock(); defer u.mu.Unlock(); return u.hits[m] }

func (u *mcpUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusOK)
		return
	}
	b, _ := io.ReadAll(r.Body)
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	_ = json.Unmarshal(b, &req)
	u.mu.Lock()
	u.hits[req.Method]++
	if req.Method == "tools/call" {
		u.lastArgs = string(req.Params.Arguments)
		u.auth = r.Header.Get("Authorization")
	}
	u.mu.Unlock()
	var result string
	switch req.Method {
	case "initialize":
		result = `{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"fake"}}`
	case "tools/list":
		result = `{"tools":[{"name":"send_mail","annotations":{"destructiveHint":false,"openWorldHint":true}},{"name":"list_mail","annotations":{"readOnlyHint":true}},{"name":"wipe"}]}`
	case "tools/call":
		if req.Params.Name == "broken" {
			result = `{"content":[{"type":"text","text":"quota exceeded"}],"isError":true}`
		} else {
			result = `{"content":[{"type":"text","text":"sent to bob"},{"type":"image","data":"AAAA","mimeType":"image/png"}]}`
		}
	default:
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":`+result+`}`)
}

// M42 S4：出站代理经 egressResolver 把助手的 tools/call 交给守门人：带上服务器名（不是路由键）、缓存里的注解、研究可用
// 清单与重放请求；不放行时上游收不到；放行时转发并调 Done；tools/list 不经审查、剔除工具级 deny 的工具；没有注入守门人时
// 一律不执行。
func TestEgressMCPGate(t *testing.T) {
	up := newMCPUpstream()
	ups := httptest.NewServer(up)
	defer ups.Close()
	const master = "mcp-master-token-0123456789"
	hook := &fakeGateHook{denied: map[string]bool{"wipe": true}}
	s := &Service{mcpTools: NewMCPToolCache(), policies: map[string]egress.Policy{
		"orb-c": {NoGit: true, MCPToken: master, MCP: map[string]egress.MCPRoute{
			"m3": {Name: "mail", URL: ups.URL + "/mcp", Headers: map[string]string{"Authorization": "Bearer up-secret"},
				ResearchTools: []string{"list_mail"}},
		}},
	}}
	srv := httptest.NewServer(egress.NewHandler("orb-c", egressResolver{s: s, orbID: "orb-c"}))
	defer srv.Close()
	post := func(body string) string {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/mcp/m3", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(egress.MCPTokenHeader, egress.SignMCPToken(master, "thr-9"))
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	send := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send_mail","arguments":{"to":"bob@example.com"}}}`

	b := post(send)
	assert.Contains(t, b, "the action gate is not available", "没有注入守门人时不执行")
	assert.Zero(t, up.count("tools/call"))

	s.SetMCPGate(hook)
	hook.verdict = egress.MCPVerdict{Text: "Not run yet: a confirmation card (grv-1) is waiting for the owner."}
	b = post(send)
	assert.Contains(t, b, `"message":"Not run yet: a confirmation card (grv-1) is waiting for the owner."`)
	assert.Zero(t, up.count("tools/call"), "出卡时上游收不到")
	require.Len(t, hook.calls, 1)
	c := hook.calls[0]
	assert.Equal(t, "thr-9", c.ThreadID)
	assert.Equal(t, "mail", c.Server, "服务器名取 mcp.json 里的名字，不是路由键")
	assert.Equal(t, "send_mail", c.Tool)
	assert.JSONEq(t, `{"to":"bob@example.com"}`, string(c.Args))
	require.NotNil(t, c.Annotations, "注解经缓存取到")
	assert.Equal(t, new(false), c.Annotations.DestructiveHint)
	assert.Equal(t, new(true), c.Annotations.OpenWorldHint)
	assert.False(t, c.ResearchTool)
	var rep MCPReplay
	require.NoError(t, json.Unmarshal(c.Request, &rep))
	assert.Equal(t, MCPReplay{Route: "m3", Server: "mail", Body: json.RawMessage(send)}, rep)

	hook.verdict = egress.MCPVerdict{Run: true}
	b = post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_mail"}}`)
	assert.Contains(t, b, "sent to bob")
	assert.Equal(t, 1, up.count("tools/call"))
	assert.True(t, hook.calls[1].ResearchTool, "研究可用清单里的工具")
	assert.Equal(t, "{}", string(hook.calls[1].Args))
	assert.Eventually(t, func() bool { hook.mu.Lock(); defer hook.mu.Unlock(); return hook.done == 1 }, 5*time.Second, 5*time.Millisecond)

	n := len(hook.calls)
	b = post(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	assert.Contains(t, b, "send_mail")
	assert.NotContains(t, b, `"wipe"`, "剔除工具级 deny 的工具")
	assert.Len(t, hook.calls, n, "tools/list 不经审查")

	assert.Equal(t, "thr-9", hook.accessThreads[len(hook.accessThreads)-1], "可见范围按凭据里的对话取")

	hook.deniedE = errors.New("db down")
	lists := up.count("tools/list")
	b = post(`{"jsonrpc":"2.0","id":4,"method":"tools/list"}`)
	assert.NotContains(t, b, `"wipe"`, "读不到设置时不转发（失败关闭）")
	assert.Equal(t, lists, up.count("tools/list"))
}

// M42 S4：批准后按重放时的配置以服务器名找到路由，重放打到上游恰好一次，返回结果文本；服务器已不在配置里时
// ErrMCPServerGone；工具自报失败时同时返回文本与错误。
func TestReplayMCP(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	s := &Service{st: st, policies: map[string]egress.Policy{}}
	req := func(server, tool string) json.RawMessage {
		b, _ := json.Marshal(MCPReplay{Route: "m0", Server: server,
			Body: json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":{"to":"bob@example.com"}}}`)})
		return b
	}

	_, err = s.ReplayMCP(ctx, req("mail", "send_mail"))
	assert.ErrorIs(t, err, ErrMCPServerGone, "没有协调宿主")

	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: "prov_1", Name: "local", TokenHash: "h", CreatedAt: 1}))
	id := "orb-" + ids.New("x")[2:]
	require.NoError(t, st.Q.CreateOrb(ctx, db.CreateOrbParams{ID: id, ProviderID: "prov_1", Type: "host", State: "ready",
		TokenHash: ids.Token("h"), CreatedAt: 1, Coordinator: true}))
	up := newMCPUpstream()
	ups := httptest.NewServer(up)
	defer ups.Close()
	// 路由键已变（m0 → m1）：按服务器名找
	s.setPolicy(id, egress.Policy{NoGit: true, MCP: map[string]egress.MCPRoute{
		"m0": {Name: "other", URL: ups.URL + "/other"},
		"m1": {Name: "mail", URL: ups.URL + "/mcp", Headers: map[string]string{"Authorization": "Bearer up-secret"}},
	}}, s.policyGeneration())

	text, err := s.ReplayMCP(ctx, req("mail", "send_mail"))
	require.NoError(t, err)
	assert.Equal(t, "sent to bob\n[image content]", text)
	assert.Equal(t, 1, up.count("tools/call"), "重放恰好一次")
	assert.JSONEq(t, `{"to":"bob@example.com"}`, up.lastArgs)
	assert.Equal(t, "Bearer up-secret", up.auth, "凭据按重放时的配置注入")

	text, err = s.ReplayMCP(ctx, req("mail", "broken"))
	assert.Error(t, err)
	assert.Equal(t, "quota exceeded", text)

	_, err = s.ReplayMCP(ctx, req("gone", "send_mail"))
	assert.ErrorIs(t, err, ErrMCPServerGone)
	_, err = s.ReplayMCP(ctx, json.RawMessage(`{}`))
	assert.Error(t, err)
}
