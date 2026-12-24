package egress

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/memory"
)

// untrustedCode 读出 403 JSON 拒绝体里的 error.code。
func untrustedCode(t *testing.T, body string) string {
	t.Helper()
	var v struct {
		Code  string `json:"code"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &v), body)
	if v.Error.Code != "" {
		return v.Error.Code
	}
	return v.Code
}

func serve(h http.Handler, method, target string, hdr map[string]string) (int, string) {
	req := httptest.NewRequest(method, target, strings.NewReader(`{}`))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// M38 第 3a 节：不可信 orb 在模型路由上用绑定主机的 proxy 模式密钥（host-bound 占位符）→ 403 untrusted_credential_denied，
// 上游收不到请求也收不到真实值；项目允许后照常替换。provider 自己的 apiKey 不受影响（/llm/ 照常）。
func TestUntrustedProxySecret(t *testing.T) {
	var hits []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.Header.Get("Authorization")+"|"+r.Header.Get("X-Api-Key"))
		_, _ = io.WriteString(w, "ok")
	}))
	defer up.Close()
	upHost := strings.Split(strings.TrimPrefix(up.URL, "http://"), ":")[0]
	secrets := map[string][2]string{"own": {"MODEL-KEY", ""}, "bound": {"BOUND-SECRET", upHost}}
	pol := Policy{Untrusted: true, Routes: map[string]Route{"p": {Origin: up.URL, SecretIDs: []string{"own"}, HostBoundIDs: []string{"bound"}}}}

	h := NewHandler("orb-u", fakeR{pol: pol, secrets: secrets})
	code, body := serve(h, "POST", "/llm/p/v1", map[string]string{"Authorization": "Bearer oryn-ph-own", "X-Api-Key": "oryn-ph-bound"})
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, CodeUntrustedDenied, untrustedCode(t, body))
	assert.Empty(t, hits, "被拒绝的请求一个字节也不发往上游")
	assert.NotContains(t, body, "BOUND-SECRET")

	code, _ = serve(h, "POST", "/llm/p/v1", map[string]string{"Authorization": "Bearer oryn-ph-own"})
	assert.Equal(t, http.StatusOK, code, "provider 自己的 apiKey 照常替换")
	require.Len(t, hits, 1)
	assert.Equal(t, "Bearer MODEL-KEY|", hits[0])

	pol.Allow.SecretIDs = []string{"bound"}
	h = NewHandler("orb-u", fakeR{pol: pol, secrets: secrets})
	code, _ = serve(h, "POST", "/llm/p/v1", map[string]string{"X-Api-Key": "oryn-ph-bound"})
	assert.Equal(t, http.StatusOK, code, "项目允许后替换成功")
	require.Len(t, hits, 2)
	assert.Equal(t, "|BOUND-SECRET", hits[1])

	// 可信 orb 的行为不变
	h = NewHandler("orb-t", fakeR{pol: Policy{Routes: pol.Routes}, secrets: secrets})
	code, _ = serve(h, "POST", "/llm/p/v1", map[string]string{"X-Api-Key": "oryn-ph-bound"})
	assert.Equal(t, http.StatusOK, code)
}

// M38 第 3a 节：不可信 orb 的 /mcp/ 只放行项目允许的路由（在核对助手凭据之前判定）；/memory/ 未允许时 403。
func TestUntrustedMCPAndMemory(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer up.Close()
	prj := "prj_A"
	mem := &memFake{callers: map[string]memory.Caller{"T-1": {OrbID: "orb-u", ThreadID: "T-1", ProjectID: &prj}}}
	pol := Policy{Untrusted: true, MCPToken: assistantTok, MCP: map[string]MCPRoute{"m0": {URL: up.URL}}}

	h := NewHandler("orb-u", fakeR{pol: pol, mem: mem})
	code, body := serve(h, "POST", "/mcp/m0/x", map[string]string{MCPTokenHeader: assistantTok})
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, CodeUntrustedDenied, untrustedCode(t, body))
	code, body = serve(h, "POST", "/memory/t/T-1/v1/default/banks", nil)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, CodeUntrustedDenied, untrustedCode(t, body))
	assert.Empty(t, mem.take(), "记忆网关收不到请求")

	pol.Allow = UntrustedAllow{MCP: []string{"m0"}, Memory: true}
	h = NewHandler("orb-u", fakeR{pol: pol, mem: mem})
	code, _ = serve(h, "POST", "/mcp/m0/x", map[string]string{MCPTokenHeader: assistantTok})
	assert.Equal(t, http.StatusOK, code)
	code, _ = serve(h, "POST", "/memory/t/T-1/v1/default/banks", nil)
	assert.Equal(t, http.StatusOK, code)
	assert.Len(t, mem.take(), 1)
}

// M38 第 3a 节：不可信 orb 的 git 令牌只给项目允许的主机；github.com 在 GitHub 集成开放时用 Agent 槽位照常；
// 托管仓库不带令牌照常。
func TestUntrustedGitHosts(t *testing.T) {
	req := func(path string) *http.Request { return httptest.NewRequest("GET", path, nil) }
	toks := map[string]string{"github.com": "gh-tok", "git.example.com": "corp-tok"}
	pol := Policy{Untrusted: true, GitRepos: map[string][]string{}, GitHub: &GitHubAccess{APIOrigin: "https://api.github.com"}}

	h := NewHandler("orb-u", fakeR{pol: pol, git: toks})
	tg, st := h.resolve(req("/git/git.example.com/a/b.git/info/refs?service=git-upload-pack"), policyOf(h))
	assert.Equal(t, http.StatusForbidden, st)
	assert.NotEmpty(t, tg.untrustedDeny)
	assert.Empty(t, tg.auth, "不注入令牌")
	_, st = h.resolve(req("/git/github.com/a/b.git/info/refs?service=git-upload-pack"), policyOf(h))
	assert.Equal(t, http.StatusOK, st, "github.com 走 Agent 槽位")
	code, body := serve(h, "GET", "/git/git.example.com/a/b.git/info/refs?service=git-upload-pack", nil)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Equal(t, CodeUntrustedDenied, untrustedCode(t, body))

	pol.Allow.GitHosts = []string{"git.example.com"}
	h = NewHandler("orb-u", fakeR{pol: pol, git: toks})
	tg, st = h.resolve(req("/git/git.example.com/a/b.git/info/refs?service=git-upload-pack"), policyOf(h))
	assert.Equal(t, http.StatusOK, st)
	assert.NotEmpty(t, tg.auth)

	// GitHub 集成没开放时 github.com 的 PAT 同样要项目允许
	pol = Policy{Untrusted: true, GitRepos: map[string][]string{}}
	h = NewHandler("orb-u", fakeR{pol: pol, git: toks})
	_, st = h.resolve(req("/git/github.com/a/b.git/info/refs?service=git-upload-pack"), policyOf(h))
	assert.Equal(t, http.StatusForbidden, st)
}
