package egress

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// agyFakeR 在 fakeR 上加内置网关（AntigravityLookup）。
type agyFakeR struct {
	fakeR
	gw http.Handler
}

func (f agyFakeR) Antigravity() http.Handler { return f.gw }

// 内置路由（M50）：没同意 → 403 且网关收不到请求；同意后网关收到去掉前缀的路径、没有 Authorization / Cookie，
// ctx 里是这台 orb 的身份（不可信标记取自策略）；Resolver 没有网关时 404。
func TestBuiltinAntigravityRoute(t *testing.T) {
	type seen struct {
		path, auth, cookie, sess string
		caller                   LLMCaller
		ok                       bool
	}
	var got []seen
	gw := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, ok := LLMCallerFrom(r.Context())
		got = append(got, seen{r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Cookie"), r.Header.Get("X-Oryn-Agy-Session"), c, ok})
		_, _ = io.WriteString(w, "ok")
	})
	consent := newConsent()
	pol := Policy{Untrusted: true, Routes: map[string]Route{
		BuiltinAntigravity: {Provider: BuiltinAntigravity, Builtin: BuiltinAntigravity},
	}}
	srv := httptest.NewServer(NewHandler("orb-a", agyFakeR{fakeR: fakeR{pol: pol, consent: consent}, gw: gw}))
	defer srv.Close()
	call := func(url string) *http.Response {
		t.Helper()
		resp := do(t, "POST", url, map[string]string{
			"Authorization": "Bearer x", "Cookie": "c=1", "X-Oryn-Agy-Session": "s1",
		})
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}

	resp := call(srv.URL + "/llm/antigravity/v1/chat/completions")
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
	assert.Equal(t, "ai_consent_required model:antigravity@antigravity.google", consentCode(t, resp))
	assert.Empty(t, got, "没有同意时网关一个请求也收不到")

	consent.set("model:antigravity@antigravity.google")
	resp = call(srv.URL + "/llm/antigravity/v1/chat/completions")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Len(t, got, 1)
	assert.Equal(t, seen{
		path: "/v1/chat/completions", sess: "s1", caller: LLMCaller{OrbID: "orb-a", Untrusted: true}, ok: true,
	}, got[0])

	// 没有网关的 Resolver（模型目录等）：探测得到 404，不会转发到任何地方
	srv2 := httptest.NewServer(NewHandler("orb-b", fakeR{pol: pol, consent: consent}))
	defer srv2.Close()
	resp = call(srv2.URL + "/llm/antigravity/v1/models")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}
