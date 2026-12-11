package egress

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 取卡判定：link-cli 的 spend-request 工具带 include card 或 outputFile（直接调用或经 call_read_tool / call_write_tool
// 包一层）算取卡；别的工具、不带卡的取法不算；参数歧义（大小写变体的键、include 类型不对）按取卡处理。
func TestPaymentCredentialCall(t *testing.T) {
	cases := []struct {
		name, tool, args string
		want             bool
	}{
		{"直接取卡", "spend-request-retrieve", `{"id":"lsrq_1","include":["card"]}`, true},
		{"下划线工具名、字符串 include", "spend_request_retrieve", `{"id":"lsrq_1","include":"link_pay_token, CARD"}`, true},
		{"经 call_read_tool", "call_read_tool", `{"name":"spend-request-retrieve","arguments":{"id":"lsrq_1","include":["card"]}}`, true},
		{"经 call_write_tool 建单并写卡号文件", "call_write_tool", `{"name":"spend-request-create","arguments":{"outputFile":"/tmp/x"}}`, true},
		{"outputFile 的别样写法", "spend-request-retrieve", `{"id":"lsrq_1","output_file":"/tmp/x"}`, true},
		{"include 键的大小写变体", "spend-request-retrieve", `{"id":"lsrq_1","Include":["card"]}`, true},
		{"include 不是字符串数组", "spend-request-retrieve", `{"id":"lsrq_1","include":{"card":true}}`, true},
		{"包了两层以上", "call_read_tool", `{"name":"call_read_tool","arguments":{"name":"call_read_tool","arguments":{"name":"spend-request-list"}}}`, true},
		{"不带卡的取法", "spend-request-retrieve", `{"id":"lsrq_1","include":["link_pay_token"]}`, false},
		{"只看状态", "call_read_tool", `{"name":"spend-request-retrieve","arguments":{"id":"lsrq_1"}}`, false},
		{"建单", "call_write_tool", `{"name":"spend-request-create","arguments":{"amount":500}}`, false},
		{"别的工具带 include card", "search_issues", `{"include":["card"]}`, false},
		{"包装的是别的工具", "call_read_tool", `{"name":"payment-methods-list","arguments":{"include":["card"]}}`, false},
		{"没有参数", "spend-request-list", ``, false},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, paymentCredentialCall(c.tool, json.RawMessage(c.args), 0), c.name)
	}
}

// 取卡的 tools/call 不论哪种凭据（助手、后台研究、免凭据的普通 orb）都在代理处回 JSON-RPC 错误，上游收不到；
// 不取卡的 spend-request 调用照常转发。
func TestPaymentCredentialBlocked(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer up.Close()
	route := map[string]MCPRoute{"m0": {URL: up.URL + "/mcp", ResearchTools: []string{"call_read_tool"}}}
	post := func(t *testing.T, pol Policy, tok, body string) []byte {
		t.Helper()
		srv := httptest.NewServer(NewHandler("orb-x", fakeR{pol: pol}))
		defer srv.Close()
		req, err := http.NewRequest("POST", srv.URL+"/mcp/m0", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set(MCPTokenHeader, tok)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		b, _ := io.ReadAll(resp.Body)
		return b
	}
	grab := `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"call_read_tool","arguments":{"name":"spend-request-retrieve","arguments":{"id":"lsrq_1","include":["card"]}}}}`
	status := `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"call_read_tool","arguments":{"name":"spend-request-retrieve","arguments":{"id":"lsrq_1"}}}}`
	for name, c := range map[string]struct {
		pol Policy
		tok string
	}{
		"助手":         {Policy{NoGit: true, MCPToken: assistantTok, MCP: route}, assistantTok},
		"后台研究":       {Policy{NoGit: true, MCPToken: assistantTok, MCPResearchToken: researchTok, MCP: route}, researchTok},
		"免凭据的普通 orb": {Policy{NoGit: true, MCPOrbOpen: true, MCP: route}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			hits.Store(0)
			var e struct {
				ID    json.RawMessage `json:"id"`
				Error struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			require.NoError(t, json.Unmarshal(post(t, c.pol, c.tok, grab), &e))
			assert.JSONEq(t, `5`, string(e.ID))
			assert.Equal(t, mcpGateErrCode, e.Error.Code)
			assert.Contains(t, e.Error.Message, "wallet_card")
			assert.Zero(t, hits.Load(), "取卡请求到不了上游")

			post(t, c.pol, c.tok, status)
			assert.EqualValues(t, 1, hits.Load(), "不取卡的照常转发")
		})
	}

	// 没经严格解析的调用方（免凭据的普通 orb）：与 spend 无关的批量请求照常转发；点名 spend 的批量请求、用 \u 转义藏起
	// 工具名的请求都不转发
	orbPol := Policy{NoGit: true, MCPOrbOpen: true, MCP: route}
	hits.Store(0)
	post(t, orbPol, "", `[{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_items"}}]`)
	assert.EqualValues(t, 1, hits.Load(), "无关的批量请求不变")
	for _, body := range []string{
		`[` + grab + `]`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"\u0073pend-request-retrieve","arguments":{"id":"lsrq_1","include":["card"]}}}`,
	} {
		hits.Store(0)
		srv := httptest.NewServer(NewHandler("orb-x", fakeR{pol: orbPol}))
		resp, err := http.Post(srv.URL+"/mcp/m0", "application/json", strings.NewReader(body))
		require.NoError(t, err)
		_ = resp.Body.Close()
		srv.Close()
		assert.Zero(t, hits.Load(), body)
	}
}
