package egress

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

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

type providerFakeR struct {
	fakeR
	lookup func(string) http.Handler
}

func (f providerFakeR) ProviderHandler(key string) http.Handler { return f.lookup(key) }

func TestManagedProviderConsent(t *testing.T) {
	for key, host := range map[string]string{"stencil": "cloud.stencil.so", "anthropic": "api.anthropic.com", "openai-codex": "chatgpt.com"} {
		t.Run(key, func(t *testing.T) {
			consent := newConsent()
			pol := Policy{Untrusted: true, Routes: map[string]Route{key: {Provider: key, Builtin: key}}}
			called := false
			h := NewHandler("orb-a", providerFakeR{fakeR{pol: pol, consent: consent}, func(k string) http.Handler {
				called = true
				require.Equal(t, key, k)
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					c, ok := LLMCallerFrom(r.Context())
					require.True(t, ok)
					assert.Equal(t, LLMCaller{OrbID: "orb-a", Untrusted: true}, c)
					assert.Equal(t, "/v1/pi/models", r.URL.Path)
					assert.Empty(t, r.Header.Get("Authorization"))
					assert.Empty(t, r.Header.Get("Cookie"))
					assert.Empty(t, r.Header.Get("X-Api-Key"))
					w.WriteHeader(http.StatusNoContent)
				})
			}})
			req := httptest.NewRequest("GET", "/llm/"+key+"/v1/pi/models", nil)
			req.Header.Set("Authorization", "Bearer x")
			req.Header.Set("Cookie", "c=1")
			req.Header.Set("X-Api-Key", "client")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			require.Equal(t, http.StatusForbidden, rec.Code)
			assert.Contains(t, rec.Body.String(), "model:"+key+"@"+host)
			assert.False(t, called)

			consent.set("model:" + key + "@" + host)
			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusNoContent, rec.Code)
		})
	}
}

func TestRedactCredentialAcrossReads(t *testing.T) {
	src := io.NopCloser(iotest.OneByteReader(strings.NewReader("data: before test-token after\n\n")))
	body := RedactCredential(src, "test-token")
	defer body.Close()
	out, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.Equal(t, "data: before [redacted] after\n\n", string(out))
}
