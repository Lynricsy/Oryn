package api_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// fakeAgy 是 agyapi.Service 的替身：记录收到的参数，按 err 字段返回错误。
type fakeAgy struct {
	mu       sync.Mutex
	status   agyapi.Status
	err      error // 非 nil 时每个方法都返回它
	patches  []agyapi.SettingsPatch
	codes    []string // FinishLogin 收到的授权码
	loginIDs []string // FinishLogin / CancelLogin 收到的 id
	calls    []string
}

func (f *fakeAgy) note(name string) (agyapi.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
	return f.status, f.err
}

func (f *fakeAgy) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeAgy) Status(context.Context) (agyapi.Status, error) { return f.note("Status") }
func (f *fakeAgy) UpdateSettings(_ context.Context, p agyapi.SettingsPatch) (agyapi.Status, error) {
	f.mu.Lock()
	f.patches = append(f.patches, p)
	f.mu.Unlock()
	return f.note("UpdateSettings")
}
func (f *fakeAgy) InstallBinary(context.Context) (agyapi.Status, error) {
	return f.note("InstallBinary")
}
func (f *fakeAgy) BeginLogin(context.Context) (agyapi.LoginStart, error) {
	_, err := f.note("BeginLogin")
	if err != nil {
		return agyapi.LoginStart{}, err
	}
	return agyapi.LoginStart{LoginID: "lg1", URL: "https://accounts.google.com/o/oauth2/auth?x=1", ExpiresAt: 42}, nil
}
func (f *fakeAgy) FinishLogin(_ context.Context, id, code string) (agyapi.Status, error) {
	f.mu.Lock()
	f.loginIDs, f.codes = append(f.loginIDs, id), append(f.codes, code)
	f.mu.Unlock()
	return f.note("FinishLogin")
}
func (f *fakeAgy) CancelLogin(_ context.Context, id string) error {
	f.mu.Lock()
	f.loginIDs = append(f.loginIDs, id)
	f.mu.Unlock()
	_, err := f.note("CancelLogin")
	return err
}
func (f *fakeAgy) SignOut(context.Context) (agyapi.Status, error)      { return f.note("SignOut") }
func (f *fakeAgy) RefreshQuota(context.Context) (agyapi.Status, error) { return f.note("RefreshQuota") }

func newAgyEnv(t *testing.T) (*h2Env, *fakeAgy, h2Cred) {
	f := &fakeAgy{status: agyapi.Status{Enabled: true, Account: agyapi.Account{State: agyapi.AccountOK}}}
	e := newH2EnvWith(t, func(s *api.Server) { s.Antigravity = &api.AntigravityDeps{Service: f} })
	return e, f, h2DeviceToken(t, e)
}

// recoverySession 造一个恢复会话：它是网页会话，但不是主人的完整会话。
func recoverySession(t *testing.T, e *h2Env) string {
	t.Helper()
	tok := "ows_recovery_agy_test"
	now := time.Now()
	require.NoError(t, e.st.Q.CreateWebSession(context.Background(), db.CreateWebSessionParams{IDHash: ids.Hash(tok), Kind: "recovery",
		CreatedAt: now.UnixMilli(), ExpiresAt: now.Add(time.Hour).UnixMilli(), LastSeenAt: now.UnixMilli(), VerifiedAt: new(now.UnixMilli())}))
	return tok
}

func TestAntigravityAPINotConfigured(t *testing.T) {
	e := newH2Env(t)
	c := h2DeviceToken(t, e)
	for _, op := range []struct{ method, path string }{
		{"GET", "/api/v1/antigravity"}, {"POST", "/api/v1/antigravity/login"}, {"DELETE", "/api/v1/antigravity/account"},
	} {
		r := e.do(op.method, op.path, c, nil)
		assert.Equal(t, 501, r.status, "%s %s: %s", op.method, op.path, r.body)
	}
}

// 规格要求的数组即使 Service 给的是 nil 也写成 []；复制时不改 Service 持有的切片。
func TestAntigravityAPIStatusArrays(t *testing.T) {
	e, f, c := newAgyEnv(t)
	shared := []agyapi.Model{{ID: "gemini-4-carbon", Name: "Gemini 4 Carbon"}}
	f.status = agyapi.Status{Models: shared, Quota: &agyapi.Quota{Groups: []agyapi.QuotaGroup{{Name: "g"}}}}
	r := e.do("GET", "/api/v1/antigravity", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	assert.NotContains(t, string(r.body), "null")
	var got struct {
		Models   []struct{ Input []string }
		Quota    struct{ Groups []struct{ Buckets []any } }
		Settings struct {
			CloakRules, BuiltinRules []any
		}
		Diagnostics struct{ DeniedHosts []any }
	}
	r.json(t, &got)
	require.Len(t, got.Models, 1)
	assert.NotNil(t, got.Models[0].Input)
	assert.NotNil(t, got.Quota.Groups[0].Buckets)
	assert.NotNil(t, got.Settings.CloakRules)
	assert.NotNil(t, got.Diagnostics.DeniedHosts)
	assert.Nil(t, shared[0].Input, "不改 Service 的切片")
	assert.Nil(t, f.status.Quota.Groups[0].Buckets, "不改 Service 的额度")

	f.status = agyapi.Status{}
	r = e.do("GET", "/api/v1/antigravity", c, nil)
	require.Equal(t, 200, r.status)
	assert.NotContains(t, string(r.body), `"quota"`, "没有额度时省略")
}

func TestAntigravityAPISettings(t *testing.T) {
	e, f, c := newAgyEnv(t)
	const path = "/api/v1/antigravity/settings"

	r := e.do("PUT", path, c, map[string]any{"enabled": true, "acknowledgeRisk": true, "systemPlacement": "append",
		"cloakRules": []map[string]any{{"id": "r1", "pattern": "foo", "replacement": "bar", "scope": "all"}}})
	require.Equal(t, 200, r.status, string(r.body))
	require.Len(t, f.patches, 1)
	p := f.patches[0]
	require.NotNil(t, p.Enabled)
	assert.True(t, *p.Enabled)
	assert.True(t, *p.AcknowledgeRisk)
	assert.Equal(t, "append", *p.SystemPlacement)
	assert.Nil(t, p.Cloak, "省略的字段保持 nil")
	assert.Equal(t, []agyapi.CloakRule{{ID: "r1", Pattern: "foo", Replacement: "bar", Scope: "all"}}, *p.CloakRules)

	// 主人的网页会话（带 CSRF）同样可以
	r = e.do("PUT", path, h2Cred{cookie: e.webSession(), csrf: true}, map[string]any{"cloak": false})
	require.Equal(t, 200, r.status, string(r.body))
	require.Len(t, f.patches, 2)
	assert.False(t, *f.patches[1].Cloak)

	// 枚举不合法：400，不进 Service
	for _, bad := range []map[string]any{
		{"systemPlacement": "system"},
		{"cloakRules": []map[string]any{{"id": "r", "pattern": "x", "replacement": "", "scope": "user"}}},
	} {
		r = e.do("PUT", path, c, bad)
		assert.Equal(t, 400, r.status, "%v: %s", bad, r.body)
		assert.Equal(t, "invalid_request", r.code(t))
	}
	assert.Len(t, f.patches, 2)

	// Service 的业务错误原样映射
	f.err = agyapi.ErrRiskAckRequired
	r = e.do("PUT", path, c, map[string]any{"enabled": true})
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "risk_ack_required", r.code(t))
	f.err = agyapi.Errorf(400, "invalid_rule", "规则 %s 不是合法的正则", "r1")
	r = e.do("PUT", path, c, map[string]any{"cloakRules": []any{}})
	assert.Equal(t, 400, r.status)
	assert.Equal(t, "invalid_rule", r.code(t))
	f.err = errors.New("磁盘坏了")
	r = e.do("PUT", path, c, map[string]any{"cloak": true})
	assert.Equal(t, 500, r.status)
}

// 启用、登录、提交授权码、取消登录只接受主人的网页会话或设备；恢复会话被拒且不进 Service。
func TestAntigravityAPIOwnerOnly(t *testing.T) {
	e, f, _ := newAgyEnv(t)
	rec := h2Cred{cookie: recoverySession(t, e), csrf: true}
	for _, op := range []struct {
		method, path string
		body         any
	}{
		{"PUT", "/api/v1/antigravity/settings", map[string]any{"enabled": true}},
		{"POST", "/api/v1/antigravity/login", nil},
		{"POST", "/api/v1/antigravity/login/lg1/code", map[string]any{"code": "4/abc"}},
		{"DELETE", "/api/v1/antigravity/login/lg1", nil},
	} {
		r := e.do(op.method, op.path, rec, op.body)
		assert.Equal(t, 403, r.status, "%s %s: %s", op.method, op.path, r.body)
	}
	assert.Empty(t, f.called())
	assert.Equal(t, 401, e.do("GET", "/api/v1/antigravity", h2Cred{}, nil).status)
}

func TestAntigravityAPILogin(t *testing.T) {
	e, f, c := newAgyEnv(t)

	r := e.do("POST", "/api/v1/antigravity/login", c, nil)
	require.Equal(t, 200, r.status, string(r.body))
	assert.JSONEq(t, `{"loginId":"lg1","url":"https://accounts.google.com/o/oauth2/auth?x=1","expiresAt":42}`, string(r.body))

	const code = "4/0AUTH-CODE-SENTINEL"
	r = e.do("POST", "/api/v1/antigravity/login/lg1/code", c, map[string]any{"code": "  " + code + "\n"})
	require.Equal(t, 200, r.status, string(r.body))
	assert.Equal(t, []string{code}, f.codes, "授权码去掉首尾空白后交给 Service")
	assert.NotContains(t, string(r.body), code)

	for _, bad := range []map[string]any{{"code": "  "}, {"code": strings.Repeat("a", 4097)}, {}} {
		r = e.do("POST", "/api/v1/antigravity/login/lg1/code", c, bad)
		assert.Equal(t, 400, r.status, "%v", bad)
	}
	assert.Len(t, f.codes, 1)

	r = e.do("DELETE", "/api/v1/antigravity/login/lg1", c, nil)
	assert.Equal(t, 204, r.status, string(r.body))

	f.err = agyapi.ErrLoginNotFound
	r = e.do("POST", "/api/v1/antigravity/login/nope/code", c, map[string]any{"code": code})
	assert.Equal(t, 404, r.status)
	assert.Equal(t, "login_not_found", r.code(t))
	assert.NotContains(t, string(r.body), code, "错误响应也不带授权码")
	r = e.do("DELETE", "/api/v1/antigravity/login/nope", c, nil)
	assert.Equal(t, 404, r.status)
	assert.Equal(t, []string{"lg1", "lg1", "nope", "nope"}, f.loginIDs)

	f.err = agyapi.ErrLoginBusy
	r = e.do("POST", "/api/v1/antigravity/login", c, nil)
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "login_busy", r.code(t))
	f.err = agyapi.ErrUnavailable
	r = e.do("POST", "/api/v1/antigravity/login", c, nil)
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "antigravity_unavailable", r.code(t))
}

func TestAntigravityAPIActions(t *testing.T) {
	e, f, c := newAgyEnv(t)

	r := e.do("POST", "/api/v1/antigravity/binary", c, nil)
	assert.Equal(t, 202, r.status, string(r.body))
	r = e.do("DELETE", "/api/v1/antigravity/account", c, nil)
	assert.Equal(t, 200, r.status, string(r.body))
	r = e.do("POST", "/api/v1/antigravity/quota/refresh", c, nil)
	assert.Equal(t, 200, r.status, string(r.body))
	var st struct{ Enabled bool }
	r.json(t, &st)
	assert.True(t, st.Enabled)
	assert.Equal(t, []string{"InstallBinary", "SignOut", "RefreshQuota"}, f.called())

	f.err = agyapi.ErrInstallBusy
	r = e.do("POST", "/api/v1/antigravity/binary", c, nil)
	assert.Equal(t, 409, r.status)
	assert.Equal(t, "install_busy", r.code(t))
}
