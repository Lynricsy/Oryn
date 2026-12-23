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

// 内置路由（M50）：网关收到去掉前缀的路径、没有 Authorization / Cookie，ctx 里是这台 orb 的身份（不可信标记取自策略）；
// 没有同意记录也照常放行；Resolver 没有网关、或内置键不认识时 404。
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
	pol := Policy{Untrusted: true, Routes: map[string]Route{
		BuiltinAntigravity: {Builtin: BuiltinAntigravity},
		"unknown":          {Builtin: "unknown"},
	}}
	srv := httptest.NewServer(NewHandler("orb-a", agyFakeR{fakeR: fakeR{pol: pol}, gw: gw}))
	defer srv.Close()
	call := func(url string) *http.Response {
		t.Helper()
		resp := do(t, "POST", url, map[string]string{
			"Authorization": "Bearer x", "Cookie": "c=1", "X-Oryn-Agy-Session": "s1",
		})
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}

	assert.Equal(t, http.StatusNotFound, call(srv.URL+"/llm/unknown/v1/chat/completions").StatusCode)
	resp := call(srv.URL + "/llm/antigravity/v1/chat/completions")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Len(t, got, 1)
	assert.Equal(t, seen{
		path: "/v1/chat/completions", sess: "s1", caller: LLMCaller{OrbID: "orb-a", Untrusted: true}, ok: true,
	}, got[0])

	// 没有网关的 Resolver（模型目录等）：探测得到 404，不会转发到任何地方
	srv2 := httptest.NewServer(NewHandler("orb-b", fakeR{pol: pol}))
	defer srv2.Close()
	resp = call(srv2.URL + "/llm/antigravity/v1/models")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

type providerFakeR struct {
	fakeR
	lookup func(string) http.Handler
}

func (f providerFakeR) ProviderHandler(key string) http.Handler { return f.lookup(key) }

// 托管登录的提供商：不带客户端凭据交给网关，没有同意记录也照常放行。
func TestManagedProviderRoute(t *testing.T) {
	for _, key := range []string{"stencil", "anthropic", "openai-codex"} {
		t.Run(key, func(t *testing.T) {
			pol := Policy{Untrusted: true, Routes: map[string]Route{key: {Builtin: key}}}
			h := NewHandler("orb-a", providerFakeR{fakeR{pol: pol}, func(k string) http.Handler {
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
