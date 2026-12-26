package providerlogin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/modelcat"
)

// 仅向临时 Core 写入无效的测试值，验证 RPC、凭据快照、模型目录和注销的真实配合。
func TestPinnedProviderLifecycle(t *testing.T) {
	path := os.Getenv("ORYN_TEST_PROVIDER_OMP")
	if path == "" {
		t.Skip("需要本地 Core")
	}
	dir := t.TempDir()
	s := New(dir, path, nil)
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	require.NoError(t, s.SetKey(ctx, "sk-stencil-invalid-integration-test"))
	require.Equal(t, []string{"stencil"}, s.Active())
	st, err := s.Status(ctx, false)
	require.NoError(t, err)
	require.Len(t, st.Providers[0].Accounts, 1)
	account := st.Providers[0].Accounts[0]
	require.Equal(t, "api_key", account.Type)
	s.Close()
	restored := New(dir, path, nil)
	defer restored.Close()
	restored.Restore()
	require.Equal(t, []string{"stencil"}, restored.Active())
	gw := restored.Handler("stencil")
	require.NotNil(t, gw)
	w := httptest.NewRecorder()
	gw.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/v1/pi/models", nil))
	require.Equal(t, 200, w.Code)
	var models struct {
		Models []struct{ Provider, ID, Kind string }
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &models))
	var chat, judge bool
	for _, m := range models.Models {
		require.Equal(t, "stencil", m.Provider)
		if m.Kind == "judge" {
			judge = true
		} else {
			chat = true
		}
	}
	require.True(t, chat, "未返回聊天模型")
	require.True(t, judge, "未返回判断模型")
	home, err := agentcfg.NewHome(t.TempDir())
	require.NoError(t, err)
	catalog := modelcat.New(modelcat.Config{OmpPath: path, Builtins: restored.Builtins, ProviderHandler: restored.Handler}, home, nil)
	result, err := catalog.Get(ctx, true)
	require.NoError(t, err)
	chat, judge = false, false
	for _, m := range result.Models {
		if m.Provider == "stencil" {
			chat = chat || m.Kind == "chat"
			judge = judge || m.Kind == "judge"
		}
	}
	require.True(t, chat && judge, "中央模型目录缺少 Stencil 对话或判断模型")
	require.NoError(t, restored.Logout(ctx, "stencil", account.ID))
	require.Empty(t, restored.Active())
	st, err = restored.Status(ctx, false)
	require.NoError(t, err)
	require.Empty(t, st.Providers[0].Accounts, "主动登出的账号不应显示为停用")
	w = httptest.NewRecorder()
	gw.ServeHTTP(w, httptest.NewRequest("GET", "/v1/pi/models", nil))
	require.Equal(t, 404, w.Code)
}

func TestStatusProjectsAccountScopedUsage(t *testing.T) {
	stale := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/snapshot":
			w.Write([]byte(`{"credentials":[{"provider":"stencil","id":1,"credential":{"type":"api_key","key":"secret"}},{"provider":"stencil","id":2,"credential":{"type":"oauth","access":"secret","email":"a@test.invalid","expires":2000},"blocks":[{"blockScope":"","blockedUntilMs":4000000000000}]}]}`))
		case "/v1/credentials/disabled":
			w.Write([]byte(`{"disabled":[{"id":7,"provider":"anthropic","type":"oauth","cause":"secret"}]}`))
		case "/v1/usage/stale":
			stale = r.Method == "POST"
			w.Write([]byte(`{"ok":true}`))
		case "/v1/usage":
			if !stale {
				http.Error(w, "stale", 500)
				return
			}
			w.Write([]byte(`{"reports":[{"provider":"stencil","metadata":{"credentialId":2,"subscriptionPlan":"Pass","token":"secret"},"fetchedAt":100,"limits":[{"label":"weekly","amount":{"usedFraction":0,"remaining":50},"window":{"resetsAt":123,"durationMs":604800000}}],"resetCredits":{"availableCount":0}},{"provider":"anthropic","metadata":{"credentialId":1},"fetchedAt":101}]}`))
		case "/v1/pi/models":
			if r.Header.Get("Authorization") != "Bearer scoped" {
				http.Error(w, "scope", 401)
				return
			}
			w.Write([]byte(`{"models":[{"provider":"stencil","id":"x/y","name":"Y","headers":{"key":"secret"}},{"provider":"stencil","id":"judge","kind":"judgment"},{"provider":"anthropic","id":"other"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	rt := &runtime{broker: server.URL, gateway: server.URL, brokerToken: "hidden", gatewayTokens: map[string]string{"stencil": "scoped"}}
	var s Service
	st, err := s.status(context.Background(), rt, true)
	require.NoError(t, err)
	require.Equal(t, []string{"stencil"}, s.Active())
	require.NotContains(t, s.Builtins()[0].Node["apiKey"], "secret")
	b, err := json.Marshal(st)
	require.NoError(t, err)
	require.NotContains(t, string(b), "secret")
	acc := st.Providers[0].Accounts
	require.Len(t, acc, 2)
	require.Nil(t, acc[0].Quota)
	require.NotNil(t, acc[1].Quota)
	require.Equal(t, "Pass", *acc[1].Quota.Plan)
	require.Zero(t, *acc[1].Quota.AvailableResets)
	require.Zero(t, *acc[1].Quota.Limits[0].UsedFraction)
	require.Equal(t, int64(123), *acc[1].Quota.Limits[0].ResetsAt)
	require.Equal(t, int64(604800000), *acc[1].Quota.Limits[0].WindowMs)
	require.Equal(t, int64(4000000000000), *acc[1].BlockedUntil)
	require.True(t, *st.Providers[2].Accounts[0].Disabled)
	require.Len(t, st.Providers[0].Models, 2)
	require.Equal(t, "judgment", st.Providers[0].Models[1].Kind)
}
