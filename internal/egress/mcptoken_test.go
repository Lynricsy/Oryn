package egress

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// M42 S4：按对话签发的 MCP 凭据。签发后验签取回对话 id；跨对话伪造、篡改、错用研究凭据当密钥一律拒绝；
// 旧格式（主凭据本身）照常通过、记为未归属；研究凭据不按对话签发，放行范围不变。
func TestMCPTokenVerify(t *testing.T) {
	pol := Policy{NoGit: true, MCPToken: assistantTok, MCPResearchToken: researchTok}
	a, b := "T-0193a1b2-aaaa", "T-0193a1b2-bbbb"
	tokA := SignMCPToken(assistantTok, a)
	require.True(t, strings.HasPrefix(tokA, a+"."))
	assert.Len(t, tokA, len(a)+1+64)

	c, ok := verifyMCPToken(pol, tokA)
	require.True(t, ok)
	assert.Equal(t, MCPCaller{ThreadID: a, Attributed: true}, c)
	// 对话 id 里带点也按最后一个点切分
	dotted := SignMCPToken(assistantTok, "x.y")
	c, ok = verifyMCPToken(pol, dotted)
	require.True(t, ok)
	assert.Equal(t, "x.y", c.ThreadID)

	c, ok = verifyMCPToken(pol, assistantTok)
	require.True(t, ok, "旧格式在一个版本内仍接受")
	assert.Equal(t, MCPCaller{}, c, "旧格式未归属")
	assert.False(t, c.Attributed)

	c, ok = verifyMCPToken(pol, researchTok)
	require.True(t, ok)
	assert.Equal(t, MCPCaller{Research: true}, c)

	sigA := tokA[len(a)+1:]
	flip := []byte(sigA)
	flip[10] ^= 1
	for name, tok := range map[string]string{
		"A 的签名配 B 的 id":  b + "." + sigA,
		"签名篡改一位":         a + "." + string(flip),
		"签名改成大写":         a + "." + strings.ToUpper(sigA),
		"签名截短":           tokA[:len(tokA)-1],
		"签名后多一位":         tokA + "0",
		"空对话 id":         "." + sigA,
		"只有对话 id":        a,
		"以研究凭据为密钥":       SignMCPToken(researchTok, a),
		"以别的主凭据为密钥":      SignMCPToken("other-master-token", a),
		"主凭据加前缀":         "x" + assistantTok,
		"空凭据":            "",
		"研究凭据拼成签发格式的 id": researchTok + "." + sigA,
	} {
		_, ok := verifyMCPToken(pol, tok)
		assert.False(t, ok, name)
	}

	// 没有主凭据时（未配置）：签发为空，任何签发格式都不接受；研究凭据照旧
	assert.Empty(t, SignMCPToken("", a))
	assert.Empty(t, SignMCPToken(assistantTok, ""))
	noMaster := Policy{NoGit: true, MCPResearchToken: researchTok}
	_, ok = verifyMCPToken(noMaster, tokA)
	assert.False(t, ok)
	_, ok = verifyMCPToken(noMaster, a+"."+mcpSig("", a))
	assert.False(t, ok)
	c, ok = verifyMCPToken(noMaster, researchTok)
	assert.True(t, ok)
	assert.True(t, c.Research)
}

// 经 resolve 走完 /mcp/ 分支：调用方随目标交给后续处理；研究凭据的放行范围不变（只到开放给研究的路由、带白名单），
// 签发的助手凭据与旧格式一样不受研究白名单限制。
func TestMCPTokenResolve(t *testing.T) {
	h := NewHandler("orb-x", fakeR{pol: Policy{
		NoGit: true, MCPToken: assistantTok, MCPResearchToken: researchTok,
		MCP: map[string]MCPRoute{
			"m0": {URL: "http://mcp.internal/mcp", ResearchTools: []string{"list_items"}},
			"m1": {URL: "http://mcp.internal/closed"},
		},
	}})
	resolve := func(path, tok string) (target, int) {
		r := httptest.NewRequest(http.MethodPost, path, nil)
		r.Header.Set(MCPTokenHeader, tok)
		return h.resolve(r, policyOf(h))
	}
	signed := SignMCPToken(assistantTok, "T-1")
	for _, key := range []string{"m0", "m1"} {
		tg, st := resolve("/mcp/"+key, signed)
		require.Equal(t, http.StatusOK, st, key)
		assert.Equal(t, MCPCaller{ThreadID: "T-1", Attributed: true}, tg.mcpCaller, key)
		assert.Nil(t, tg.mcpAllow, key)

		tg, st = resolve("/mcp/"+key, assistantTok)
		require.Equal(t, http.StatusOK, st, key)
		assert.Equal(t, MCPCaller{}, tg.mcpCaller, key)
		assert.Nil(t, tg.mcpAllow, key)
	}

	tg, st := resolve("/mcp/m0", researchTok)
	require.Equal(t, http.StatusOK, st)
	assert.Equal(t, MCPCaller{Research: true}, tg.mcpCaller)
	assert.Equal(t, []string{"list_items"}, tg.mcpAllow)
	_, st = resolve("/mcp/m1", researchTok)
	assert.Equal(t, http.StatusForbidden, st, "研究凭据到不了没开放给研究的路由")

	sigT2 := SignMCPToken(assistantTok, "T-2")[len("T-2")+1:]
	tg, st = resolve("/mcp/m0", "T-2x."+sigT2)
	assert.Equal(t, http.StatusForbidden, st)
	assert.Equal(t, "MCP 只对全局助手开放", tg.deny)
}

// 端到端：签发的凭据转发到上游且凭据头被去掉；伪造的凭据 403，上游收不到。
func TestMCPTokenProxy(t *testing.T) {
	var hits atomic.Int32
	var gotTok atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotTok.Store(r.Header.Get(MCPTokenHeader))
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer up.Close()
	srv := httptest.NewServer(NewHandler("orb-x", fakeR{pol: Policy{NoGit: true, MCPToken: assistantTok, MCP: map[string]MCPRoute{
		"m0": {URL: up.URL + "/mcp"},
	}}}))
	defer srv.Close()
	post := func(tok string) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp/m0", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		req.Header.Set(MCPTokenHeader, tok)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	assert.Equal(t, http.StatusOK, post(SignMCPToken(assistantTok, "T-1")))
	assert.Equal(t, int32(1), hits.Load())
	assert.Equal(t, "", gotTok.Load(), "凭据头不转给上游")

	forged := "T-2." + SignMCPToken(assistantTok, "T-1")[len("T-1")+1:]
	assert.Equal(t, http.StatusForbidden, post(forged))
	assert.Equal(t, int32(1), hits.Load(), "伪造的凭据到不了上游")
}
