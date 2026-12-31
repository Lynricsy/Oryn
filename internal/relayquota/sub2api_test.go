package relayquota_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/relayquota"
)

const scopedKey = "adm_sc_ab12_secretpart"

// sub2api 是照 0.2.34（73c6954）的管理接口写的假服务：鉴权、权限、返回的外壳都一样。受限密钥被拒是
// middleware/admin_auth.go 里的 403 加 FORBIDDEN，没同意合规声明是 admin_compliance.go 里的 423。
type sub2api struct {
	*httptest.Server
	mu       sync.Mutex
	full     bool // 密钥是全权的
	down     bool // 一律回 500
	noList   bool
	noUsage  bool
	wall     func(http.ResponseWriter) // 前面的网关自己答了，没到 sub2api
	accounts string
	usage    map[string]string // 账号编号 → /usage 的 data；没有的回 502
	hits     []string
}

func newSub2api(t *testing.T) *sub2api {
	s := &sub2api{accounts: `[]`, usage: map[string]string{}}
	deny := func(w http.ResponseWriter, code int) {
		w.WriteHeader(code)
		name := map[int]string{403: "FORBIDDEN", 423: "ADMIN_COMPLIANCE_ACK_REQUIRED"}[code]
		_, _ = w.Write([]byte(`{"code":"` + name + `","message":"内部说明 ` + scopedKey + `"}`))
	}
	ok := func(w http.ResponseWriter, data string) {
		_, _ = w.Write([]byte(`{"code":0,"message":"success","data":` + data + `}`))
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.hits = append(s.hits, r.Method+" "+r.URL.RequestURI())
		path, api := strings.CutPrefix(r.URL.Path, "/sub/api/v1/admin")
		switch {
		case s.wall != nil:
			s.wall(w)
		case !api:
			http.NotFound(w, r)
		case s.down:
			deny(w, 500)
		case r.Header.Get("X-Api-Key") != scopedKey:
			deny(w, 401)
		case path == "/system/version" && s.full:
			ok(w, `{"version":"0.2.34"}`)
		case path == "/accounts" && !s.noList:
			ok(w, `{"items":`+s.accounts+`,"total":1,"page":1}`)
		case strings.HasSuffix(path, "/usage") && !s.noUsage:
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/accounts/"), "/usage")
			if s.usage[id] == "" {
				deny(w, 502)
				return
			}
			ok(w, s.usage[id])
		default:
			deny(w, 403)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *sub2api) set(f func()) { s.mu.Lock(); defer s.mu.Unlock(); f() }
func (s *sub2api) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.hits...)
}

const (
	twoAccounts = `[{"id":7,"name":"me@example.com","platform":"anthropic","type":"oauth"},
		{"id":8,"name":"team","platform":"openai","type":"oauth","credentials":{"plan_type":"pro"}},
		{"id":9,"name":"按量","platform":"anthropic","type":"apikey"}]`
	claudeUsage = `{"updated_at":"2027-01-01T00:00:00Z","five_hour":{"utilization":42.5,"resets_at":"2027-01-01T03:00:00Z"},
		"seven_day":{"utilization":100,"resets_at":null},"seven_day_sonnet":{"utilization":3,"resets_at":"2027-01-03T00:00:00Z"},
		"seven_day_fable":{"utilization":0,"utilization_unknown":true}}`
)

func newSub2apiEnv(t *testing.T) (*env, *sub2api) {
	e, s := newEnv(t), newSub2api(t)
	s.accounts, s.usage["7"], s.usage["8"] = twoAccounts, claudeUsage, `{"needs_reauth":true}`
	e.key("p", "sk-relay")
	e.models(yml("p", newRelay(t).URL))
	e.settled("p")
	return e, s
}

func (e *env) trySub2api(url, key string) *apigen.RelayQuotaError {
	e.t.Helper()
	e.skip(time.Minute) // 不用上次的结果
	got, err := e.s.Try(context.Background(), "p", apigen.RelayQuotaTry{Mode: apigen.RelayQuotaSub2API, URL: &url, Token: &key})
	require.NoError(e.t, err)
	b, _ := json.Marshal(got)
	assert.NotContains(e.t, string(b), "adm_sc_", "密钥和对方的原文不进返回内容")
	return got.Error
}

func TestSub2apiReads(t *testing.T) {
	e, s := newSub2apiEnv(t)
	// 从浏览器抄来的地址也认
	_, err := e.s.Put(context.Background(), "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaSub2API, URL: new(s.URL + "/sub/admin/accounts?page=2"), Token: new(scopedKey)})
	require.NoError(t, err)
	q := e.settled("p")
	assert.Equal(t, s.URL+"/sub", q.URL)
	assert.True(t, q.HasToken)
	require.Nil(t, q.Reading.Error)
	assert.Equal(t, apigen.RelayQuotaFromSub2API, q.Reading.Source)
	require.Len(t, q.Reading.Accounts, 2, "按量付费的不列")
	a, b := q.Reading.Accounts[0], q.Reading.Accounts[1]
	assert.Equal(t, "claude", *a.Vendor)
	require.Len(t, a.Windows, 3, "只有本地统计、上游没给的不算")
	assert.InDelta(t, 0.425, *a.Windows[0].UsedFraction, 1e-9)
	assert.Equal(t, time.Date(2027, 1, 1, 3, 0, 0, 0, time.UTC).UnixMilli(), *a.Windows[0].ResetsAt)
	assert.Nil(t, a.Windows[1].ResetsAt)
	assert.Equal(t, "Sonnet", *a.Windows[2].Model)
	assert.Equal(t, apigen.RelayQuotaLoginExpired, *b.Error)
	assert.Equal(t, "pro", *b.Plan)
	for _, h := range s.seen() {
		assert.True(t, strings.HasPrefix(h, "GET /sub/api/v1/admin/"), h)
		assert.NotContains(t, h, "force")
	}

	// 有一个账号没读到：它留着上次的数，别的照常
	s.set(func() { s.usage["7"], s.hits = "", nil })
	e.skip(10 * time.Minute)
	q = e.settled("p")
	require.Nil(t, q.Reading.Error)
	assert.Equal(t, apigen.RelayQuotaUnavailable, *q.Reading.Accounts[0].Error)
	assert.Equal(t, a.Windows, q.Reading.Accounts[0].Windows)
	assert.Equal(t, a.SeenAt, q.Reading.Accounts[0].SeenAt)
}

const (
	askVersion  = "GET /sub/api/v1/admin/system/version"
	askAccounts = "GET /sub/api/v1/admin/accounts?page=1&page_size=100"
)

// 权限在 sub2api 那边随时能改：不确认是受限的就不存，每次读账号之前也重新确认。
func TestSub2apiConfirmsEveryTime(t *testing.T) {
	ctx := context.Background()
	e, s := newSub2apiEnv(t)
	put := func() error {
		_, err := e.s.Put(ctx, "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaSub2API, URL: new(s.URL + "/sub"), Token: new(scopedKey)})
		return err
	}
	refused := func(why string, code apigen.RelayQuotaErrorCode) {
		t.Helper()
		var bad *relayquota.RefusedError
		require.ErrorAs(t, put(), &bad, why)
		assert.Equal(t, code, bad.Code, why)
		assert.NotContains(t, bad.Error(), scopedKey)
		q := e.settled("p")
		assert.False(t, q.HasToken, why)
		assert.Equal(t, apigen.RelayQuotaAuto, q.Mode, why)
		assert.NotContains(t, s.seen(), askAccounts, why)
	}
	s.set(func() { s.full = true })
	refused("全权的，没试过就直接存", apigen.RelayErrFullAccess)
	s.set(func() { s.full, s.down = false, true })
	refused("确认不了权限", apigen.RelayErrStatus)

	// 存进去以后第一次读就碰上对方出错，恢复时已经成了全权的
	s.set(func() { s.down = false })
	require.NoError(t, put())
	e.settled("p")
	for _, down := range []bool{true, false} {
		s.set(func() { s.down, s.full, s.hits = down, !down, nil })
		e.skip(10 * time.Minute)
		q := e.settled("p")
		assert.Equal(t, []string{askVersion}, s.seen(), "没确认受限就不读账号")
		if down {
			assert.Equal(t, apigen.RelayErrStatus, q.Reading.Error.Code)
			assert.NotEmpty(t, q.Reading.Accounts, "上次的数留着")
		} else {
			assert.Equal(t, apigen.RelayErrFullAccess, q.Reading.Error.Code)
			assertNamesOnly(t, q.Reading.Accounts, "me@example.com", "team")
		}
	}

	// 全权的不留着：密钥删掉，原因还写着，主人点刷新也不再去问
	assert.False(t, e.settled("p").HasToken)
	metas, err := e.vault.List(ctx)
	require.NoError(t, err)
	assert.Len(t, metas, 1, "只剩供应商自己的密钥")
	s.set(func() { s.hits = nil })
	e.skip(10 * time.Minute)
	_, err = e.s.List(ctx, true)
	require.NoError(t, err)
	q := e.settled("p")
	assert.Equal(t, apigen.RelayErrFullAccess, q.Reading.Error.Code)
	assert.Empty(t, s.seen())
	// 换一把受限的就好了
	s.set(func() { s.full = false })
	require.NoError(t, put())
	assert.Nil(t, e.settled("p").Reading.Error)
}

func TestSub2apiErrors(t *testing.T) {
	e, s := newSub2apiEnv(t)
	base := s.URL + "/sub"
	for _, key := range []string{"admin-0123456789", "sk-relay"} {
		assert.Equal(t, apigen.RelayErrNotScoped, e.trySub2api(base, key).Code)
	}
	assert.Equal(t, apigen.RelayErrNoKey, e.trySub2api(base, "").Code)
	assert.Empty(t, s.seen(), "不是受限密钥的一个请求都不发")

	assert.Equal(t, apigen.RelayErrUnauthorized, e.trySub2api(base, scopedKey+"x").Code)
	assert.Equal(t, apigen.RelayErrNotFound, e.trySub2api(s.URL, scopedKey).Code)

	s.set(func() { s.full, s.hits = true, nil })
	assert.Equal(t, apigen.RelayErrFullAccess, e.trySub2api(base, scopedKey).Code)
	assert.Equal(t, []string{"GET /sub/api/v1/admin/system/version"}, s.seen(), "全权密钥读账号会带回凭据，读之前就停")

	s.set(func() { s.full, s.noList = false, true })
	assert.Equal(t, apigen.RelayErrMissingPermission, e.trySub2api(base, scopedKey).Code)
	s.set(func() { s.noList, s.noUsage = false, true })
	assert.Equal(t, apigen.RelayErrMissingPermission, e.trySub2api(base, scopedKey).Code)
	s.set(func() { s.noUsage, s.accounts = false, `[]` })
	assert.Equal(t, apigen.RelayErrNoAccounts, e.trySub2api(base, scopedKey).Code)
	// 认过之后才改成全权的：账号列表的样子变了，马上停
	s.set(func() {
		s.accounts = `[{"id":7,"name":"a","platform":"anthropic","type":"oauth","updated_at":"2027-01-01T00:00:00Z","credentials":{"access_token":"adm_sc_leak"}}]`
	})
	assert.Equal(t, apigen.RelayErrFullAccess, e.trySub2api(base, scopedKey).Code)
}

// 只认 sub2api 自己的拒绝。别的 403 说明不了密钥是不是受限的：不保存，也不读账号。
func TestSub2apiOnlyTrustsItsOwnRefusal(t *testing.T) {
	ctx := context.Background()
	answer := func(code int, body string) func(http.ResponseWriter) {
		return func(w http.ResponseWriter) { w.WriteHeader(code); _, _ = w.Write([]byte(body)) }
	}
	for name, c := range map[string]struct {
		wall func(http.ResponseWriter)
		want apigen.RelayQuotaErrorCode
	}{
		"网关的网页":      {answer(403, `<html>Forbidden</html>`), apigen.RelayErrUnconfirmed},
		"别的错误码":      {answer(403, `{"code":"ACCESS_DENIED","message":"no"}`), apigen.RelayErrUnconfirmed},
		"码是数字":       {answer(403, `{"code":403,"message":"FORBIDDEN"}`), apigen.RelayErrUnconfirmed},
		"空的":         {answer(403, ``), apigen.RelayErrUnconfirmed},
		"没同意合规声明":    {answer(423, `{"code":"ADMIN_COMPLIANCE_ACK_REQUIRED","message":"x"}`), apigen.RelayErrCompliance},
		"别处的 423 不算": {answer(423, `locked`), apigen.RelayErrStatus},
	} {
		t.Run(name, func(t *testing.T) {
			e, s := newSub2apiEnv(t)
			base := s.URL + "/sub"
			put := func() error {
				_, err := e.s.Put(ctx, "p", apigen.RelayQuotaUpdate{Mode: apigen.RelayQuotaSub2API, URL: &base, Token: new(scopedKey)})
				return err
			}
			s.set(func() { s.wall = c.wall })
			assert.Equal(t, c.want, e.trySub2api(base, scopedKey).Code)
			var bad *relayquota.RefusedError
			require.ErrorAs(t, put(), &bad)
			assert.Equal(t, c.want, bad.Code)
			assert.False(t, e.settled("p").HasToken)
			assert.NotContains(t, s.seen(), askAccounts)

			// 存好以后才这样的：密钥没被证明有问题，留着它和上次的数，下次再确认
			s.set(func() { s.wall = nil })
			require.NoError(t, put())
			require.Nil(t, e.settled("p").Reading.Error)
			s.set(func() { s.wall, s.hits = c.wall, nil })
			e.skip(10 * time.Minute)
			q := e.settled("p")
			assert.Equal(t, c.want, q.Reading.Error.Code)
			assert.True(t, q.HasToken)
			assert.NotEmpty(t, q.Reading.Accounts[0].Windows)
			assert.Equal(t, []string{askVersion}, s.seen())
		})
	}
}

// 密钥只发给填它的那个地址、那种来源。
func TestSub2apiKeyStaysPut(t *testing.T) {
	ctx := context.Background()
	e, s := newSub2apiEnv(t)
	other := newRelay(t)
	put := func(mode apigen.RelayQuotaMode, url string, key *string) error {
		_, err := e.s.Put(ctx, "p", apigen.RelayQuotaUpdate{Mode: mode, URL: &url, Token: key})
		return err
	}
	require.Error(t, put(apigen.RelayQuotaSub2API, s.URL+"/sub", new("admin-0123456789")), "全权密钥不存")
	require.NoError(t, put(apigen.RelayQuotaSub2API, s.URL+"/sub", new(scopedKey)))
	require.True(t, e.settled("p").HasToken)

	// 同一个地址换成约定接口：不带着这把密钥去问
	before := len(s.seen())
	_, err := e.s.Try(ctx, "p", apigen.RelayQuotaTry{Mode: apigen.RelayQuotaURL, URL: new(s.URL + "/sub/api/v1/admin/accounts")})
	require.NoError(t, err)
	assert.Len(t, s.seen(), before+1)
	require.NoError(t, put(apigen.RelayQuotaURL, s.URL+"/q", nil))
	assert.False(t, e.settled("p").HasToken)

	// 换了地址没重填：删掉，也不发
	require.NoError(t, put(apigen.RelayQuotaSub2API, s.URL+"/sub", new(scopedKey)))
	e.settled("p")
	require.NoError(t, put(apigen.RelayQuotaSub2API, other.URL, nil))
	q := e.settled("p")
	assert.False(t, q.HasToken)
	assert.Equal(t, apigen.RelayErrNoKey, q.Reading.Error.Code)
	assert.Empty(t, other.seen())
}
