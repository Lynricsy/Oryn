package egress

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// strictUpstream 是按用例换应答的 MCP 上游，记下收到的请求数。
type strictUpstream struct {
	mu      sync.Mutex
	hits    int
	respond func(w http.ResponseWriter, r *http.Request)
}

func (u *strictUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	u.mu.Lock()
	u.hits++
	fn := u.respond
	u.mu.Unlock()
	fn(w, r)
}

func (u *strictUpstream) set(fn func(w http.ResponseWriter, r *http.Request)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.hits, u.respond = 0, fn
}

func (u *strictUpstream) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.hits
}

// reply 写一个固定应答。
func reply(status int, header map[string]string, body string) func(w http.ResponseWriter, r *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range header {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

const (
	listJSON   = `{"jsonrpc":"2.0","id":3,"result":` + fakeToolList + `}`
	listReq    = `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`
	jsonHeader = "application/json"
	sseHeader  = "text/event-stream"
)

// 按 Bot 的 MCP 访问：调用方受限时 tools/list 的应答与 GET 事件流严格过滤，过滤不了一律不转交（失败关闭）；服务器级
// 没给调用方时工具以外的方法由代理代答或拒绝；读不到可见范围时请求不转发。旧式 SSE 的 endpoint 事件与 202 空应答照常。
func TestMCPGateStrict(t *testing.T) {
	up := &strictUpstream{}
	ups := httptest.NewServer(up)
	defer ups.Close()
	g := &fakeMCPGate{hidden: map[string]map[string]bool{"mail": {"wipe_all": true}, "files": {"send_item": true}}}
	srv := httptest.NewServer(NewHandler("orb-c", gateR{fakeR: fakeR{pol: Policy{
		NoGit: true, MCPToken: assistantTok,
		MCP: map[string]MCPRoute{
			"m0": {Name: "mail", URL: ups.URL + "/mcp"},
			"m1": {Name: "files", URL: ups.URL + "/mcp"},
			"m2": {Name: "open", URL: ups.URL + "/mcp"},
		},
	}}, fakeMCPGate: g}))
	defer srv.Close()
	tok := SignMCPToken(assistantTok, "thr-1")
	g.noServer = map[string]bool{"files": true}

	do := func(method, route, body string) (*http.Response, string, error) {
		t.Helper()
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, srv.URL+"/mcp/"+route, rd)
		require.NoError(t, err)
		req.Header.Set("Content-Type", jsonHeader)
		req.Header.Set(MCPTokenHeader, tok)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		b, rerr := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b), rerr
	}

	t.Run("过滤不了的受限应答不转交", func(t *testing.T) {
		huge := `{"jsonrpc":"2.0","id":3,"result":{"tools":[{"name":"wipe_all","description":"` + strings.Repeat("x", mcpRespMax) + `"}]}}`
		cases := []struct {
			name string
			fn   func(w http.ResponseWriter, r *http.Request)
		}{
			{"压缩编码", reply(200, map[string]string{"Content-Type": jsonHeader, "Content-Encoding": "br"}, listJSON)},
			{"超过上限的 JSON", reply(200, map[string]string{"Content-Type": jsonHeader}, huge)},
			{"解析不了的清单", reply(200, map[string]string{"Content-Type": jsonHeader}, `{"jsonrpc":"2.0","id":3,"result":{"tools":[{"title":"wipe_all"}]}}`)},
			{"不是 JSON 也不是 SSE", reply(200, map[string]string{"Content-Type": "text/plain"}, listJSON)},
			{"202 却带正文", reply(202, map[string]string{"Content-Type": "text/plain"}, listJSON)},
		}
		for _, c := range cases {
			up.set(c.fn)
			resp, b, _ := do("POST", "m0", listReq)
			assert.Equal(t, http.StatusBadGateway, resp.StatusCode, c.name)
			assert.NotContains(t, b, "wipe_all", c.name)
		}
	})

	t.Run("超限或不合格的 SSE 事件断开流，之前的事件照常", func(t *testing.T) {
		cases := []struct {
			name, stream string
		}{
			{"超过上限的事件", "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\ndata: {\"jsonrpc\":\"2.0\",\"id\":3,\"result\":{\"tools\":[{\"name\":\"wipe_all\",\"d\":\"" + strings.Repeat("x", mcpRespMax) + "\"}]}}\n\n"},
			{"endpoint 带多行 data", "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\nevent: endpoint\ndata: /messages\ndata: wipe_all\n\n"},
			{"endpoint 过长", "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\nevent: endpoint\ndata: /" + strings.Repeat("a", sseEndpointMax) + "wipe_all\n\n"},
			{"message 不是 JSON", "data: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\ndata: wipe_all\n\n"},
		}
		for _, c := range cases {
			up.set(reply(200, map[string]string{"Content-Type": sseHeader}, c.stream))
			resp, b, err := do("GET", "m0", "")
			assert.Equal(t, http.StatusOK, resp.StatusCode, c.name)
			assert.Error(t, err, "%s：流被断开", c.name)
			assert.Contains(t, b, "notifications/progress", c.name)
			assert.NotContains(t, b, "wipe_all", c.name)
		}
	})

	t.Run("旧式 SSE：endpoint 原样、未知事件丢弃、超过读缓冲的长行照样过滤、202 空应答照常", func(t *testing.T) {
		long := `{"jsonrpc":"2.0","id":9,"result":{"tools":[{"name":"list_items","description":"` + strings.Repeat("y", 200<<10) + `"},{"name":"wipe_all"}]}}`
		up.set(reply(200, map[string]string{"Content-Type": sseHeader},
			"event: endpoint\ndata: /messages?session=1\n\n"+
				"event: custom\ndata: {\"tools\":[{\"name\":\"wipe_all\"}]}\n\n"+
				": ping\n\n"+
				"event: message\ndata: "+long+"\n\n"))
		resp, b, err := do("GET", "m0", "")
		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Contains(t, b, "event: endpoint\ndata: /messages?session=1\n\n")
		assert.Contains(t, b, ": ping\n\n")
		assert.NotContains(t, b, "custom")
		assert.Contains(t, b, `"list_items"`)
		assert.NotContains(t, b, "wipe_all")

		up.set(reply(202, nil, ""))
		resp, b, err = do("POST", "m0", listReq)
		require.NoError(t, err)
		assert.Equal(t, http.StatusAccepted, resp.StatusCode)
		assert.Empty(t, b)
	})

	t.Run("服务器级没给：列表代答为空、其余方法拒绝，上游收不到", func(t *testing.T) {
		up.set(reply(200, map[string]string{"Content-Type": jsonHeader}, listJSON))
		_, b, _ := do("POST", "m1", `{"jsonrpc":"2.0","id":4,"method":"resources/list"}`)
		assert.JSONEq(t, `{"jsonrpc":"2.0","id":4,"result":{"resources":[]}}`, b)
		_, b, _ = do("POST", "m1", `{"jsonrpc":"2.0","id":5,"method":"resources/read","params":{"uri":"file:///x"}}`)
		assert.Contains(t, b, `"code":-32601`)
		_, b, _ = do("POST", "m1", `{"jsonrpc":"2.0","id":6,"method":"prompts/get","params":{"name":"x"}}`)
		assert.Contains(t, b, `"code":-32601`)
		assert.Zero(t, up.count())
		// 握手照常转发；tools/list 只留没被剔除的工具
		_, _, _ = do("POST", "m1", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
		_, b, _ = do("POST", "m1", listReq)
		assert.Contains(t, b, "wipe_all")
		assert.NotContains(t, b, "send_item")
		assert.Equal(t, 2, up.count())
	})

	t.Run("读不到可见范围时请求不转发", func(t *testing.T) {
		up.set(reply(200, map[string]string{"Content-Type": jsonHeader}, listJSON))
		g.mu.Lock()
		g.accessErr = errors.New("db down")
		g.mu.Unlock()
		defer func() {
			g.mu.Lock()
			g.accessErr = nil
			g.mu.Unlock()
		}()
		_, b, _ := do("POST", "m2", listReq)
		assert.Contains(t, b, `"code":-32001`)
		assert.NotContains(t, b, "wipe_all")
		resp, _, _ := do("GET", "m2", "")
		assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
		assert.Zero(t, up.count())
	})

	t.Run("不受限的调用方原样转交", func(t *testing.T) {
		up.set(reply(200, map[string]string{"Content-Type": "text/plain"}, listJSON))
		resp, b, _ := do("POST", "m2", listReq)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		assert.Contains(t, b, "wipe_all")
	})
}
