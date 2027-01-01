package relayquota_test

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/relayquota"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

type hit struct{ path, auth string }

// relay 是一个假反代，记下收到的每个请求。
type relay struct {
	*httptest.Server
	mu    sync.Mutex
	hits  []hit
	reply map[string]func(http.ResponseWriter)
}

func newRelay(t *testing.T) *relay {
	r := &relay{reply: map[string]func(http.ResponseWriter){}}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.hits = append(r.hits, hit{req.URL.Path, req.Header.Get("Authorization")})
		f := r.reply[req.URL.Path]
		r.mu.Unlock()
		if f == nil {
			http.NotFound(w, req)
			return
		}
		f(w)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *relay) say(path, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reply[path] = func(w http.ResponseWriter) { _, _ = w.Write([]byte(body)) }
}

func (r *relay) seen() []hit {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]hit(nil), r.hits...)
}

type env struct {
	t     *testing.T
	s     *relayquota.Service
	st    *store.Store
	vault *secrets.Vault
	mu    sync.Mutex
	yml   string
	now   time.Time
}

func (e *env) models(s string) { e.mu.Lock(); e.yml = s; e.mu.Unlock() }
func (e *env) skip(d time.Duration) {
	e.mu.Lock()
	e.now = e.now.Add(d)
	e.mu.Unlock()
}

func newEnv(t *testing.T) *env {
	st := storetest.Open(t, context.Background(), t.TempDir())
	t.Cleanup(func() { _ = st.Close() })
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	e := &env{t: t, st: st, vault: secrets.NewVault(st, box), now: time.Now()}
	e.s = relayquota.New(relayquota.Config{Store: st, Vault: e.vault,
		Models: func() ([]byte, error) { e.mu.Lock(); defer e.mu.Unlock(); return []byte(e.yml), nil },
		Now:    func() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.now }})
	t.Cleanup(e.s.Close)
	return e
}

func (e *env) key(provider, value string) {
	_, err := e.vault.Put(context.Background(), agentcfg.ModelKeySecretName(provider), secrets.ModeProxy, value, []string{"127.0.0.1"})
	require.NoError(e.t, err)
}

// settled 等后台读完再给出一个供应商。
func (e *env) settled(provider string) apigen.RelayQuota {
	e.t.Helper()
	var out apigen.RelayQuota
	require.Eventually(e.t, func() bool {
		l, err := e.s.List(context.Background(), false)
		require.NoError(e.t, err)
		for _, p := range l.Providers {
			if p.Provider == provider {
				out = p
				return !p.Checking
			}
		}
		return false
	}, 5*time.Second, 5*time.Millisecond)
	return out
}

func yml(key, base string) string {
	return fmt.Sprintf("providers:\n  %s:\n    baseUrl: %s\n    apiKey: %q\n    models: [{id: m}]\n", key, base, agentcfg.SecretRef(agentcfg.ModelKeySecretName(key)))
}

const oneAccount = `{"accounts":[{"name":"a@example.com","provider":"claude","windows":[{"used":42,"minutes":300}]}]}`

// 配好反代就自动认出来：先问约定接口，再问 codex-lb；用的是它自己的密钥。
func TestDiscover(t *testing.T) {
	for name, tc := range map[string]struct {
		path, reply string
		hidden401   bool
		source      apigen.RelayQuotaSource
		hits        []string
	}{
		"约定接口":     {path: "/x/v1/quotas", reply: oneAccount, source: apigen.RelayQuotaContract, hits: []string{"/x/v1/quotas"}},
		"codex-lb": {path: "/x/v1/usage", reply: `{"upstream_limits":[{"limit_type":"credits","limit_window":"5h","max_value":10,"current_value":4,"reset_at":"2027-01-01T00:00:00Z"}]}`, source: apigen.RelayQuotaCodexLB, hits: []string{"/x/v1/quotas", "/x/v1/usage"}},
		"没有额度":     {source: apigen.RelayQuotaNone, hits: []string{"/x/v1/quotas", "/x/v1/usage"}},
		"网页兜底":     {path: "/x/v1/quotas", reply: `<!doctype html>`, source: apigen.RelayQuotaNone, hits: []string{"/x/v1/quotas", "/x/v1/usage"}},
	} {
		t.Run(name, func(t *testing.T) {
			e, r := newEnv(t), newRelay(t)
			if tc.path != "" {
				r.say(tc.path, tc.reply)
			}
			e.key("p", "sk-relay")
			e.models(yml("p", r.URL+"/x/v1/"))
			q := e.settled("p")
			assert.Equal(t, tc.source, q.Reading.Source)
			var got []string
			for _, h := range r.seen() {
				got = append(got, h.path)
				assert.Equal(t, "Bearer sk-relay", h.auth)
			}
			assert.Equal(t, tc.hits, got)

			e.skip(time.Hour)
			e.settled("p")
			if tc.source == apigen.RelayQuotaNone {
				assert.Len(t, r.seen(), len(tc.hits), "没有就不再问")
				require.Equal(t, apigen.RelayErrNotFound, q.Reading.Error.Code)
			} else {
				assert.Greater(t, len(r.seen()), len(tc.hits), "过了五分钟再读一次")
				require.Len(t, q.Reading.Accounts, 1)
			}
		})
	}
}

// 换了密钥或地址就重新认一遍。
func TestReprobeOnConfigChange(t *testing.T) {
	e, r := newEnv(t), newRelay(t)
	e.key("p", "old")
	e.models(yml("p", r.URL))
	require.Equal(t, apigen.RelayQuotaNone, e.settled("p").Reading.Source)
	r.say("/v1/quotas", oneAccount)
	assert.Equal(t, apigen.RelayQuotaNone, e.settled("p").Reading.Source)
	time.Sleep(2 * time.Millisecond) // 密钥版本按毫秒记
	e.key("p", "new")
	assert.Equal(t, apigen.RelayQuotaContract, e.settled("p").Reading.Source)
}

// 暂时读不到：留着上次的数和时刻，标出这次没读到。令牌不对时不留。
func TestKeepsLastReading(t *testing.T) {
	e, r := newEnv(t), newRelay(t)
	r.say("/v1/quotas", oneAccount)
	e.models("providers:\n  p: {baseUrl: " + r.URL + "}\n")
	first := e.settled("p").Reading
	require.Len(t, first.Accounts, 1)
	assert.Empty(t, r.seen()[0].auth, "没写密钥就不带")

	r.mu.Lock()
	r.reply["/v1/quotas"] = func(w http.ResponseWriter) { w.WriteHeader(http.StatusInternalServerError) }
	r.mu.Unlock()
	e.skip(6 * time.Minute)
	got := e.settled("p").Reading
	assert.Len(t, got.Accounts, 1)
	assert.Equal(t, first.ReadAt, got.ReadAt)
	assert.NotNil(t, got.Error)
}

// 重读失败后 30 秒内再问不再打扰对方，但答的仍是那次失败，不能变回像是刚确认过的旧数。
func TestFailedRereadSticks(t *testing.T) {
	e, r := newEnv(t), newRelay(t)
	r.say("/v1/quotas", `{"name":"a","windows":[{"used":100,"minutes":300}]}`)
	e.models("providers:\n  p: {baseUrl: " + r.URL + "}\n")
	require.Nil(t, e.settled("p").Reading.Error)

	r.mu.Lock()
	r.reply["/v1/quotas"] = func(w http.ResponseWriter) { w.WriteHeader(http.StatusInternalServerError) }
	r.mu.Unlock()
	e.skip(time.Minute)
	for _, later := range []time.Duration{0, 10 * time.Second} {
		e.skip(later)
		asked := len(r.seen())
		q, _, err := e.s.One(context.Background(), "p", true)
		require.NoError(t, err)
		assert.Len(t, q.Reading.Accounts, 1, later)
		assert.NotNil(t, q.Reading.Error, later)
		if later > 0 {
			assert.Len(t, r.seen(), asked, "30 秒内不再问")
		}
	}
}

// assertNamesOnly 核对只剩厂家、账号名和键，一个数都没留。
func assertNamesOnly(t *testing.T, got []apigen.RelayQuotaAccount, names ...string) {
	t.Helper()
	require.Len(t, got, len(names))
	for i, a := range got {
		assert.Equal(t, apigen.RelayQuotaAccount{Key: a.Key, Name: names[i], Vendor: a.Vendor, NoReading: new(true), Windows: []apigen.RelayQuotaWindow{}, Models: a.Models, Auto: a.Auto}, a)
		assert.NotEmpty(t, a.Key)
	}
}

// 令牌或密钥不能用了：只留名字，界面才说得出是哪份额度读不到。换来源、地址、令牌或删掉供应商，名字一起没。
func TestLostAccessKeepsNames(t *testing.T) {
	ctx := context.Background()
	status := func(code int) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) { w.WriteHeader(code) }
	}
	const full = `{"accounts":[{"name":"a@example.com","provider":"claude","plan":"Max","seen":"2026-12-27T14:00:00Z","windows":[{"used":100,"minutes":300,"resets_at":"2099-01-01T00:00:00Z"}]}]}`
	setup := func(t *testing.T, auto bool) (*env, *relay, string) {
		e, r := newEnv(t), newRelay(t)
		r.say("/v1/quotas", full)
		e.key("p", "sk-relay")
		e.models(yml("p", r.URL))
		require.Nil(t, e.settled("p").Reading.Error)
		raw := r.URL + "/v1/quotas"
		if !auto {
			_, err := e.s.Put(ctx, "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaURL, URL: &raw, Token: new("t")})
			require.NoError(t, err)
		}
		require.Len(t, e.settled("p").Reading.Accounts[0].Windows, 1)
		r.mu.Lock()
		r.reply["/v1/quotas"] = status(401)
		r.mu.Unlock()
		e.skip(10 * time.Minute)
		return e, r, raw
	}
	for name, auto := range map[string]bool{"自动认出来的": true, "单独地址": false} {
		t.Run(name, func(t *testing.T) {
			e, r, raw := setup(t, auto)
			for range 3 { // 再读几次也还是这个原因，不会变成「没有这个接口」
				q := e.settled("p")
				require.NotNil(t, q.Reading.Error)
				assert.Equal(t, apigen.RelayErrUnauthorized, q.Reading.Error.Code)
				assert.Equal(t, apigen.RelayQuotaContract, q.Reading.Source)
				assertNamesOnly(t, q.Reading.Accounts, "a@example.com")
				e.skip(10 * time.Minute)
			}
			// 中间断一下，名字还在，也不会凭空多出数来
			r.mu.Lock()
			r.reply["/v1/quotas"] = status(500)
			r.mu.Unlock()
			assertNamesOnly(t, e.settled("p").Reading.Accounts, "a@example.com")
			// 能读了就照常
			r.say("/v1/quotas", full)
			e.skip(10 * time.Minute)
			a := e.settled("p").Reading.Accounts[0]
			assert.Nil(t, a.NoReading)
			assert.Len(t, a.Windows, 1)

			r.mu.Lock()
			r.reply["/v1/quotas"] = status(403)
			r.mu.Unlock()
			e.skip(10 * time.Minute)
			assertNamesOnly(t, e.settled("p").Reading.Accounts, "a@example.com")
			for why, in := range map[string]apigen.RelayQuotaUpdate{
				"重填令牌": {Mode: apigen.RelayQuotaURL, URL: &raw, Token: new("other")},
				"换地址":  {Mode: apigen.RelayQuotaURL, URL: new(raw + "?x=1")},
				"不显示":  {Mode: apigen.RelayQuotaOff},
			} {
				_, err := e.s.Put(ctx, "p", in)
				require.NoError(t, err)
				assert.Empty(t, e.settled("p").Reading.Accounts, why)
			}
		})
	}
	t.Run("删掉供应商", func(t *testing.T) {
		e, r, _ := setup(t, true)
		assertNamesOnly(t, e.settled("p").Reading.Accounts, "a@example.com")
		e.models("providers: {}\n")
		l, err := e.s.List(ctx, false)
		require.NoError(t, err)
		assert.Empty(t, l.Providers)
		e.models(yml("p", r.URL))
		assert.Empty(t, e.settled("p").Reading.Accounts)
	})
	t.Run("接口没了不留", func(t *testing.T) {
		e, r, _ := setup(t, false)
		r.mu.Lock()
		delete(r.reply, "/v1/quotas")
		r.mu.Unlock()
		assert.Empty(t, e.settled("p").Reading.Accounts)
	})
}

// 单独地址只带主人另填的令牌；令牌只发给填写时的那个地址。
func TestOwnURL(t *testing.T) {
	ctx := context.Background()
	e, r, side, other := newEnv(t), newRelay(t), newRelay(t), newRelay(t)
	side.say("/q", oneAccount)
	other.say("/q", oneAccount)
	e.key("p", "sk-relay")
	e.models(yml("p", r.URL))
	e.settled("p")

	put := func(raw string, token *string) apigen.RelayQuota {
		_, err := e.s.Put(ctx, "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaURL, URL: &raw, Token: token,
			Bindings: apigen.RelayQuotaBindings{"claude:a@example.com": {"brand:anthropic"}}})
		require.NoError(t, err)
		return e.settled("p")
	}
	q := put(side.URL+"/q", new("side-token"))
	assert.True(t, q.HasToken)
	require.Len(t, q.Reading.Accounts, 1)
	assert.Equal(t, []string{"brand:anthropic"}, q.Bindings["claude:a@example.com"])
	assert.Equal(t, []hit{{"/q", "Bearer side-token"}}, side.seen())

	// 不重填令牌就换到另一个地址：试一下和保存都不带
	_, err := e.s.Try(ctx, "p", apigen.RelayQuotaTry{Mode: apigen.RelayQuotaURL, URL: new(other.URL + "/q?a=1")})
	require.NoError(t, err)
	q = put(other.URL+"/q", nil)
	assert.False(t, q.HasToken)
	for _, h := range other.seen() {
		assert.Empty(t, h.auth)
	}

	// 换回自动：令牌与地址都不留
	_, err = e.s.Put(ctx, "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaAuto})
	require.NoError(t, err)
	assert.Empty(t, e.settled("p").URL)
	metas, err := e.vault.List(ctx)
	require.NoError(t, err)
	assert.Len(t, metas, 1)
}

// 跳转不跟，密钥不会到别的主机。
func TestNoRedirect(t *testing.T) {
	e, r, evil := newEnv(t), newRelay(t), newRelay(t)
	evil.say("/v1/quotas", oneAccount)
	r.mu.Lock()
	for _, p := range []string{"/v1/quotas", "/v1/usage"} {
		r.reply[p] = func(w http.ResponseWriter) {
			w.Header().Set("Location", evil.URL+"/v1/quotas")
			w.WriteHeader(http.StatusFound)
		}
	}
	r.mu.Unlock()
	e.key("p", "sk-relay")
	e.models(yml("p", r.URL))
	assert.Empty(t, e.settled("p").Reading.Accounts)
	assert.Empty(t, evil.seen())
}

// 内网可以，云主机元数据不行，公网明文不行。地址都不会真的连出去。
func TestBlockedAddresses(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.models("providers:\n  p: {baseUrl: 'http://127.0.0.1:1'}\n")
	for raw, want := range map[string]apigen.RelayQuotaErrorCode{
		"http://169.254.169.254/latest":    apigen.RelayErrBlockedAddress,
		"https://169.254.169.254/latest":   apigen.RelayErrBlockedAddress,
		"http://[::ffff:169.254.169.254]/": apigen.RelayErrBlockedAddress,
		"http://100.100.100.200/":          apigen.RelayErrBlockedAddress,
		"http://0.0.0.0/":                  apigen.RelayErrBlockedAddress,
		"http://203.0.113.9/v1/quotas":     apigen.RelayErrInsecureURL,
		"http://127.0.0.1:1/v1/quotas":     apigen.RelayErrUnreachable,
	} {
		got, err := e.s.Try(ctx, "p", apigen.RelayQuotaTry{Mode: apigen.RelayQuotaURL, URL: &raw})
		require.NoError(t, err, raw)
		require.NotNil(t, got.Error, raw)
		assert.Equal(t, want, got.Error.Code, raw)
	}
	for _, raw := range []string{"", "ftp://a", "https://u:p@a.example/", "a.example"} {
		_, err := e.s.Try(ctx, "p", apigen.RelayQuotaTry{Mode: apigen.RelayQuotaURL, URL: &raw})
		var bad *relayquota.InvalidError
		assert.ErrorAs(t, err, &bad, raw)
	}
	_, err := e.s.Try(ctx, "nope", apigen.RelayQuotaTry{Mode: apigen.RelayQuotaAuto})
	assert.ErrorIs(t, err, relayquota.ErrNotFound)
}

// 同一个地址 30 秒内只取一次：试一下之后保存不会再打扰对方。
func TestTryThenSaveFetchesOnce(t *testing.T) {
	ctx := context.Background()
	e, r := newEnv(t), newRelay(t)
	e.models("providers:\n  p: {baseUrl: " + r.URL + "}\n")
	e.settled("p")
	before := len(r.seen())
	e.skip(time.Minute)
	r.say("/v1/quotas", oneAccount)
	got, err := e.s.Try(ctx, "p", apigen.RelayQuotaTry{Mode: apigen.RelayQuotaAuto})
	require.NoError(t, err)
	require.Len(t, got.Accounts, 1)
	_, err = e.s.Put(ctx, "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaAuto})
	require.NoError(t, err)
	assert.Equal(t, apigen.RelayQuotaContract, e.settled("p").Reading.Source)
	assert.Len(t, r.seen(), before+1)
}

// 绑定、地址和令牌跟着供应商走：改名带过去，删掉一起删，models.yml 写错时都留着。
func TestFollowsModelsYML(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T) (*env, *relay) {
		e, r := newEnv(t), newRelay(t)
		r.say("/q", oneAccount)
		e.models("providers:\n  p: {baseUrl: " + r.URL + "}\n")
		_, err := e.s.Put(ctx, "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaURL, URL: new(r.URL + "/q"), Token: new("t0ken"),
			Bindings: apigen.RelayQuotaBindings{"claude:a@example.com": {"model:m"}}})
		require.NoError(t, err)
		e.settled("p")
		return e, r
	}
	tokens := func(e *env) (names []string) {
		l, err := e.vault.List(ctx)
		require.NoError(e.t, err)
		for _, m := range l {
			names = append(names, m.Name)
		}
		return names
	}
	t.Run("改名", func(t *testing.T) {
		e, r := setup(t)
		e.models("providers:\n  renamed: {baseUrl: " + r.URL + "}\n")
		e.s.Reconcile(ctx)
		q := e.settled("renamed")
		assert.Equal(t, r.URL+"/q", q.URL)
		assert.True(t, q.HasToken)
		assert.Equal(t, []string{"model:m"}, q.Bindings["claude:a@example.com"])
		assert.Equal(t, []string{"quota/renamed/token"}, tokens(e))
	})
	t.Run("换了地址的新供应商不继承", func(t *testing.T) {
		e, _ := setup(t)
		e.models("providers:\n  renamed: {baseUrl: 'http://127.0.0.1:1'}\n")
		e.s.Reconcile(ctx)
		assert.Empty(t, e.settled("renamed").Bindings)
		assert.Empty(t, tokens(e))
	})
	t.Run("删掉", func(t *testing.T) {
		e, r := setup(t)
		e.models("providers: {}\n")
		e.s.Reconcile(ctx)
		assert.Empty(t, tokens(e))
		e.models("providers:\n  p: {baseUrl: " + r.URL + "}\n")
		assert.Empty(t, e.settled("p").Bindings, "再加回来也是新的")
	})
	t.Run("写错时留着", func(t *testing.T) {
		e, r := setup(t)
		for _, bad := range []string{"providers: [", "providers:\n  p: oops\n", "providers:\n  - p\n", "- providers\n"} {
			e.models(bad)
			e.s.Reconcile(ctx)
			_, _ = e.s.List(ctx, false)
		}
		e.models("providers:\n  p: {baseUrl: " + r.URL + "}\n")
		q := e.settled("p")
		assert.True(t, q.HasToken)
		assert.Len(t, q.Bindings, 1)
	})
}

// 反代后来才加上接口：平时不去问，主人点刷新就重新认。
func TestRefreshReprobes(t *testing.T) {
	e, r := newEnv(t), newRelay(t)
	e.key("p", "sk-relay")
	e.models(yml("p", r.URL))
	require.Equal(t, apigen.RelayQuotaNone, e.settled("p").Reading.Source)
	r.say("/v1/quotas", oneAccount)
	e.skip(time.Hour)
	require.Equal(t, apigen.RelayQuotaNone, e.settled("p").Reading.Source)
	_, err := e.s.List(context.Background(), true)
	require.NoError(t, err)
	assert.Equal(t, apigen.RelayQuotaContract, e.settled("p").Reading.Source)
}

// 模型响应里的限额头直接就能显示；有约定接口时以接口为准。
func TestObserve(t *testing.T) {
	e, r := newEnv(t), newRelay(t)
	e.models("providers:\n  p: {baseUrl: " + r.URL + "}\n")
	h := http.Header{}
	h.Set("Anthropic-Ratelimit-Unified-5h-Utilization", "0.42")
	e.s.Observe("p", h)
	q := e.settled("p")
	assert.Equal(t, apigen.RelayQuotaHeaders, q.Reading.Source)
	require.Len(t, q.Reading.Accounts, 1)
	assert.InDelta(t, 0.42, *q.Reading.Accounts[0].Windows[0].UsedFraction, 1e-9)

	r.say("/v1/quotas", oneAccount)
	e.skip(time.Minute)
	_, err := e.s.Put(context.Background(), "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaAuto})
	require.NoError(t, err)
	assert.Equal(t, apigen.RelayQuotaContract, e.settled("p").Reading.Source)

	_, err = e.s.Put(context.Background(), "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaOff})
	require.NoError(t, err)
	assert.Empty(t, e.settled("p").Reading.Accounts, "选了不显示")
}

// 密钥限定了主机、地址却被改到别处：不发。
func TestKeyHostBound(t *testing.T) {
	e, r := newEnv(t), newRelay(t)
	r.say("/v1/quotas", oneAccount)
	u, err := url.Parse(r.URL)
	require.NoError(t, err)
	e.key("p", "sk-relay")
	e.models(yml("p", strings.Replace(r.URL, u.Hostname(), "localhost", 1)))
	q := e.settled("p")
	require.NotNil(t, q.Reading.Error)
	assert.Equal(t, apigen.RelayErrNoKey, q.Reading.Error.Code)
	assert.Empty(t, r.seen())
}

// 取的途中换了令牌：旧令牌取回来的不算数，接着按新的取。
func TestEditDuringRead(t *testing.T) {
	ctx := context.Background()
	e, r := newEnv(t), newRelay(t)
	e.models(yml("p", r.URL))
	e.key("p", "sk-relay")
	e.settled("p")
	asked, release := make(chan struct{}, 1), make(chan struct{})
	r.mu.Lock()
	r.reply["/q"] = func(w http.ResponseWriter) {
		asked <- struct{}{}
		<-release
		_, _ = w.Write([]byte(oneAccount))
	}
	r.mu.Unlock()
	put := func(token string) {
		_, err := e.s.Put(ctx, "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaURL, URL: new(r.URL + "/q"), Token: &token})
		require.NoError(t, err)
	}
	put("old")
	<-asked
	r.say("/q", `{"accounts":[{"name":"new@example.com","provider":"claude","windows":[{"used":7,"minutes":300}]}]}`)
	put("new")
	close(release)
	got := e.settled("p").Reading
	require.Len(t, got.Accounts, 1)
	assert.Equal(t, "new@example.com", got.Accounts[0].Name)
	assert.Equal(t, hit{"/q", "Bearer new"}, r.seen()[len(r.seen())-1])
}

// 第一次就没连上：恢复后不用主人动手也能认出来。
func TestRetriesFirstFailure(t *testing.T) {
	e, r := newEnv(t), newRelay(t)
	e.key("p", "sk-relay")
	r.mu.Lock()
	r.reply["/v1/quotas"] = func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) }
	r.mu.Unlock()
	e.models(yml("p", r.URL))
	require.Equal(t, apigen.RelayQuotaNone, e.settled("p").Reading.Source)
	r.say("/v1/quotas", oneAccount)
	e.skip(10 * time.Minute)
	assert.Equal(t, apigen.RelayQuotaContract, e.settled("p").Reading.Source)
}

// 列表按名称组装。查第一个供应商的令牌时，让第二个供应商的后台读取先完成。
type duringTokenRead struct {
	*sql.DB
	run func()
}

func (d duringTokenRead) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if len(args) == 1 && args[0] == "quota/a/token" {
		d.run()
	}
	return d.DB.QueryRowContext(ctx, query, args...)
}

func TestListDoesNotReportEmptyReadingAsFinished(t *testing.T) {
	ctx := t.Context()
	e, r := newEnv(t), newRelay(t)
	e.models("providers:\n  a: {baseUrl: " + r.URL + "/a}\n  p: {baseUrl: " + r.URL + "}\n")
	_, err := e.s.Put(ctx, "a", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaOff})
	require.NoError(t, err)
	r.say("/v1/quotas", oneAccount)
	e.st.ReadQ = db.New(duringTokenRead{e.st.ReadDB, sync.OnceFunc(func() {
		q, ok, err := e.s.One(ctx, "p", true)
		require.NoError(t, err)
		require.True(t, ok)
		require.Len(t, q.Reading.Accounts, 1)
	})})
	list, err := e.s.List(ctx, false)
	require.NoError(t, err)
	require.Len(t, list.Providers, 2)
	assert.False(t, list.Providers[0].Checking)
	p := list.Providers[1]
	require.Equal(t, "p", p.Provider)
	require.True(t, p.Checking, "返回的是启动检查前的快照，页面仍需轮询")
	got := e.settled("p")
	require.Len(t, got.Reading.Accounts, 1)
	assert.Equal(t, "a@example.com", got.Reading.Accounts[0].Name)
}

const codexUsage = `{"upstream_limits":[{"limit_type":"credits","limit_window":"5h","max_value":10,"current_value":4,"reset_at":"2027-01-01T00:00:00Z"}]}`

// codex-lb 的读数里没有账号名：供应商改名后，选过的模型还对得上。
func TestRenameKeepsCodexLBBinding(t *testing.T) {
	ctx := context.Background()
	e, r := newEnv(t), newRelay(t)
	r.say("/v1/usage", codexUsage)
	e.models("providers:\n  p: {baseUrl: " + r.URL + "}\n")
	first := e.settled("p")
	require.Len(t, first.Reading.Accounts, 1)
	key := first.Reading.Accounts[0].Key
	_, err := e.s.Put(ctx, "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaAuto, Bindings: apigen.RelayQuotaBindings{key: {"model:m"}}})
	require.NoError(t, err)
	e.models("providers:\n  renamed: {baseUrl: " + r.URL + "}\n")
	e.skip(time.Hour)
	q := e.settled("renamed")
	require.Len(t, q.Reading.Accounts, 1)
	assert.Equal(t, key, q.Reading.Accounts[0].Key)
	assert.Equal(t, []string{"model:m"}, q.Bindings[q.Reading.Accounts[0].Key])
}

// 主人改名时旧名的请求还在途中。它的回包不能重建旧行，否则改回原名时会丢掉绑定。
func TestRenameDuringRefreshKeepsBinding(t *testing.T) {
	ctx := t.Context()
	e, r := newEnv(t), newRelay(t)
	r.say("/v1/usage", codexUsage)
	original := "providers:\n  p: {baseUrl: " + r.URL + "}\n"
	e.models(original)
	first := e.settled("p")
	require.Len(t, first.Reading.Accounts, 1)
	key := first.Reading.Accounts[0].Key
	bindings := apigen.RelayQuotaBindings{key: {"model:m"}}
	_, err := e.s.Put(ctx, "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaAuto, Bindings: bindings})
	require.NoError(t, err)
	e.settled("p")
	e.skip(time.Minute)

	check := func(name string) {
		t.Helper()
		q, ok, err := e.s.One(ctx, name, false)
		require.NoError(t, err)
		require.True(t, ok)
		require.Len(t, q.Reading.Accounts, 1)
		assert.Equal(t, key, q.Reading.Accounts[0].Key)
		assert.Equal(t, bindings, q.Bindings)
	}
	q := renameDuringRefresh(t, e, r, func() { check("renamed") })
	assert.Equal(t, bindings, q.Bindings)
	assert.Len(t, q.Reading.Accounts, 1)
	e.models(original)
	check("p")
}

// 首次刷新还没有可随改名迁移的读数。新名暂时没有账号时，页面必须知道还要再查。
func TestRenameDuringFirstRefreshKeepsChecking(t *testing.T) {
	e, r := newEnv(t), newRelay(t)
	e.models("providers:\n  p: {baseUrl: " + r.URL + "}\n")
	q := renameDuringRefresh(t, e, r, nil)
	require.Empty(t, q.Reading.Accounts)
	require.True(t, q.Checking, "首读期间改名，不能以空账号结束轮询")
	got := e.settled("renamed")
	require.Len(t, got.Reading.Accounts, 1)
	assert.Equal(t, "renamed", got.Reading.Accounts[0].Name)
	assert.Equal(t, []hit{{"/v1/quotas", ""}, {"/v1/usage", ""}}, r.seen(), "同地址的读数应复用，不重复请求反代")
}

func renameDuringRefresh(t *testing.T, e *env, r *relay, beforeReply func()) apigen.RelayQuota {
	t.Helper()
	ctx := t.Context()
	asked, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	r.mu.Lock()
	r.reply["/v1/usage"] = func(w http.ResponseWriter) {
		close(asked)
		<-release
		_, _ = w.Write([]byte(codexUsage))
	}
	r.mu.Unlock()
	done := make(chan error, 1)
	var refreshed apigen.RelayQuotaList
	go func() {
		var err error
		refreshed, err = e.s.List(ctx, true)
		done <- err
	}()
	select {
	case <-asked:
	case err := <-done:
		t.Fatalf("刷新没有请求用量：%v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("没有收到刷新请求")
	}
	r.say("/v1/usage", codexUsage)
	e.models("providers:\n  renamed: {baseUrl: " + r.URL + "}\n")
	e.s.Reconcile(ctx)
	if beforeReply != nil {
		beforeReply()
	}
	unblock()
	require.NoError(t, <-done)
	require.Len(t, refreshed.Providers, 1)
	require.Equal(t, "renamed", refreshed.Providers[0].Provider)
	return refreshed.Providers[0]
}

// 自己写接口的人改一次试一次：改好以后马上再试，要看到新的结果。
func TestTryIsNeverStale(t *testing.T) {
	ctx := context.Background()
	e, r := newEnv(t), newRelay(t)
	e.models("providers:\n  p: {baseUrl: " + r.URL + "}\n")
	for _, in := range []apigen.RelayQuotaTry{{Mode: apigen.RelayQuotaAuto}, {Mode: apigen.RelayQuotaURL, URL: new(r.URL + "/v1/quotas")}} {
		r.say("/v1/quotas", `{"accounts":[{"name":"a@example.com"}]}`)
		got, err := e.s.Try(ctx, "p", in)
		require.NoError(t, err)
		assert.NotEmpty(t, got.Issues)
		r.say("/v1/quotas", oneAccount)
		got, err = e.s.Try(ctx, "p", in)
		require.NoError(t, err)
		assert.Empty(t, got.Issues, in.Mode)
		assert.Len(t, got.Accounts, 1, in.Mode)
	}
}

// 接口在、只是写得不对时，自动模式也要指出是哪里，不能说没有这个接口。
func TestAutoNamesWrongShape(t *testing.T) {
	e, r := newEnv(t), newRelay(t)
	e.models("providers:\n  p: {baseUrl: " + r.URL + "}\n")
	r.say("/v1/quotas", `{"name":"a@example.com","quota":42}`)
	got, err := e.s.Try(context.Background(), "p", apigen.RelayQuotaTry{Mode: apigen.RelayQuotaAuto})
	require.NoError(t, err)
	assert.Nil(t, got.Error)
	assert.Equal(t, apigen.RelayQuotaNone, got.Source)
	assert.Equal(t, []apigen.RelayQuotaIssue{{Code: apigen.RelayIssueMissing, Path: "windows"}}, got.Issues)
}

// 连不上的几种原因要分得开：没传完、证书不受信任、端口不是 https。
func TestTellsConnectionFailuresApart(t *testing.T) {
	e := newEnv(t)
	e.models("providers:\n  p: {baseUrl: http://127.0.0.1:1}\n")
	short := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "500")
		_, _ = w.Write([]byte(oneAccount))
	}))
	defer short.Close()
	self := httptest.NewUnstartedServer(http.NotFoundHandler())
	self.Config.ErrorLog = log.New(io.Discard, "", 0)
	self.StartTLS()
	defer self.Close()
	for raw, want := range map[string]apigen.RelayQuotaErrorCode{
		short.URL:                 apigen.RelayErrIncomplete,
		self.URL:                  apigen.RelayErrTLS,
		"https" + short.URL[4:]:   apigen.RelayErrTLS,
		"https://no-such.invalid": apigen.RelayErrUnknownHost,
		"http://127.0.0.1:1":      apigen.RelayErrUnreachable,
	} {
		got, err := e.s.Try(context.Background(), "p", apigen.RelayQuotaTry{Mode: apigen.RelayQuotaURL, URL: &raw})
		require.NoError(t, err, raw)
		require.NotNil(t, got.Error, raw)
		assert.Equal(t, want, got.Error.Code, raw)
	}
}
