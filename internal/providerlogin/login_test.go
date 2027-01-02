package providerlogin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
)

const (
	stencilURL    = "https://auth.stencil.so/oauth/authorize?state=nonce&redirect_uri=http%3A%2F%2F127.0.0.1%3A54547%2Fcallback"
	stencilReturn = "http://127.0.0.1:54547/callback?code=test-only&state=nonce"
)

// 用测试程序的独立子进程扮演 Core，走真实管道、JSONL 解码与回收路径。没有账号、网络或用户环境。
func TestLoginRPCChild(t *testing.T) {
	mode := os.Getenv("ORYN_TEST_LOGIN_RPC")
	if mode == "" {
		return
	}
	in, out := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	fmt.Println(`{"type":"ready"}`)
	var req struct {
		ID, Type, ProviderID, Action, APIKey string
		CredentialID                         int
	}
	require.NoError(t, in.Decode(&req))
	require.NotEmpty(t, req.ID)
	fmt.Println(`{"type":"response","id":"unrelated","success":false}`)
	switch req.Type {
	case "login":
		if req.ProviderID == "openai-codex-device" {
			fmt.Println(`{"type":"extension_ui_request","id":"url","method":"open_url","url":"https://auth.openai.com/codex/device","instructions":"Enter code: ABCD-2345"}`)
			if mode == "hold" {
				var wait any
				_ = in.Decode(&wait)
				return
			}
			break
		}
		require.Equal(t, "stencil", req.ProviderID)
		require.NoError(t, out.Encode(map[string]string{"type": "extension_ui_request", "id": "url", "method": "open_url", "url": stencilURL, "launchUrl": "http://127.0.0.1:54547/launch"}))
		if mode == "mismatch" {
			fmt.Println(`{"type":"extension_ui_request","id":"input","method":"input","authCodeFor":"other"}`)
			return
		}
		fmt.Println(`{"type":"extension_ui_request","id":"input","method":"input","authCodeFor":"url"}`)
		var reply struct{ Type, ID, Value string }
		require.NoError(t, in.Decode(&reply))
		require.Equal(t, "extension_ui_response", reply.Type)
		require.Equal(t, "input", reply.ID)
		require.Equal(t, stencilReturn, reply.Value)
	case "logout":
		require.Equal(t, "anthropic", req.ProviderID)
		require.Equal(t, 42, req.CredentialID)
		require.Equal(t, "sign-out-local", req.Action)
	case "set_api_key":
		require.Equal(t, "stencil", req.ProviderID)
		require.Equal(t, "test-only", req.APIKey)
	default:
		t.Fatalf("unexpected command %q", req.Type)
	}
	require.NoError(t, out.Encode(map[string]any{"type": "response", "id": req.ID, "command": req.Type, "success": mode != "fail", "error": "test-only"}))
}

func loginFixture(t *testing.T, mode string) (*logins, *atomic.Int32) {
	t.Helper()
	count := new(atomic.Int32)
	l := &logins{changed: func() { count.Add(1) }, command: func(context.Context) (*exec.Cmd, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestLoginRPCChild$")
		cmd.Env = []string{"ORYN_TEST_LOGIN_RPC=" + mode}
		return cmd, nil
	}}
	t.Cleanup(l.close)
	return l, count
}

// 真实 Core + 独立的临时 HOME。只验证能生成供远程浏览器使用的授权链接，不打开网页、接触账号或兑换令牌。
func TestLoginRealOmp(t *testing.T) {
	h := newHost(t.TempDir(), coretest.SharedNatives(t, coretest.Omp(t, "../..")))
	t.Cleanup(h.close)
	l := newLogins(h, nil)
	t.Cleanup(l.close)
	for _, provider := range []string{"stencil", "openai-codex", "anthropic", "anthropic-long-lived"} {
		t.Run(provider, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			flow, err := l.begin(ctx, provider)
			require.NoError(t, err)
			require.Equal(t, "pending", flow.State)
			require.True(t, strings.HasPrefix(flow.URL, "https://"))
			require.NoError(t, l.cancel(flow.ID))
		})
	}
}

func TestLoginStartupTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &logins{command: func(ctx context.Context) (*exec.Cmd, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		defer l.close()
		_, err := l.begin(t.Context(), "stencil")
		require.ErrorIs(t, err, context.DeadlineExceeded)
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		assert.ErrorIs(t, l.setKey(ctx, "test-only"), context.Canceled, "过期的登录不应继续占用写入名额")
	})
}

func TestLoginRPCBrowser(t *testing.T) {
	l, changes := loginFixture(t, "browser")
	ctx, cancel := context.WithCancel(t.Context())
	flow, err := l.begin(ctx, "stencil")
	cancel() // HTTP 请求返回不能中止授权。
	require.NoError(t, err)
	require.Equal(t, "pending", flow.State)
	assert.Equal(t, stencilURL, flow.URL)
	assert.Greater(t, flow.ExpiresAt, time.Now().UnixMilli())
	_, err = l.begin(t.Context(), "anthropic")
	assert.ErrorIs(t, err, errBusy)
	_, err = l.submit(t.Context(), flow.ID, strings.Replace(stencilReturn, "nonce", "other", 1))
	assert.ErrorIs(t, err, errInvalid)
	got, err := l.submit(t.Context(), flow.ID, stencilReturn)
	require.NoError(t, err)
	require.Equal(t, "complete", got.State)
	assert.Empty(t, got.URL)
	assert.EqualValues(t, 1, changes.Load())
	poll, err := l.poll(flow.ID)
	require.NoError(t, err)
	assert.Equal(t, got, poll)
	_, err = l.submit(t.Context(), flow.ID, stencilReturn)
	assert.Error(t, err)
}

func TestLoginRPCDevice(t *testing.T) {
	l, changes := loginFixture(t, "hold")
	var keys []string
	l.credentials = func(p string, key, login bool) {
		if key && !login {
			keys = append(keys, p)
		} else {
			keys = append(keys, "unexpected")
		}
	}
	flow, err := l.begin(t.Context(), "openai-codex-device")
	require.NoError(t, err)
	assert.Equal(t, "ABCD-2345", flow.DeviceCode)
	_, err = l.submit(t.Context(), flow.ID, stencilReturn)
	assert.ErrorIs(t, err, errInvalid)
	require.NoError(t, l.cancel(flow.ID))
	_, err = l.poll(flow.ID)
	assert.ErrorIs(t, err, errMissing)
	assert.Zero(t, changes.Load())
	require.NoError(t, l.setKey(t.Context(), " test-only "))
	require.NoError(t, l.logout(t.Context(), "anthropic", 42))
	assert.EqualValues(t, 2, changes.Load())
	assert.Equal(t, []string{"stencil"}, keys, "取消和登出都不能解除等待")
}

func TestLoginRPCDeviceCompletesWithoutInput(t *testing.T) {
	l, changes := loginFixture(t, "device")
	var loggedIn string
	l.credentials = func(p string, key, login bool) {
		if !key && login {
			loggedIn = p
		}
	}
	flow, err := l.begin(t.Context(), "openai-codex-device")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		got, err := l.poll(flow.ID)
		return err == nil && got.State == "complete" && got.DeviceCode == ""
	}, 3*time.Second, 10*time.Millisecond)
	assert.Equal(t, "openai-codex", loggedIn)
	assert.EqualValues(t, 1, changes.Load())
}

func TestLoginCallback(t *testing.T) {
	for _, tc := range []struct {
		name, provider, link, input string
		valid                       bool
	}{
		{"Stencil", "stencil", stencilURL, stencilReturn, true},
		{"Codex 备用端口", "openai-codex", "https://auth.openai.com/oauth/authorize?state=x&redirect_uri=http://localhost:1457/auth/callback", "http://localhost:1457/auth/callback?code=test&state=x&scope=test", true},
		{"Claude", "anthropic", "https://claude.ai/oauth/authorize?state=x&redirect_uri=http://localhost:54545/callback", "test#x", true},
		{"Claude 长效", "anthropic-long-lived", "https://claude.ai/oauth/authorize?state=x&redirect_uri=http://localhost:54545/callback", "test#x", true},
		{"Claude 错误状态", "anthropic", "https://claude.ai/oauth/authorize?state=x&redirect_uri=http://localhost:54545/callback", "test#y", false},
		{"错误地址", "stencil", stencilURL, "https://example.org/callback?code=test&state=nonce", false},
		{"错误端口", "stencil", stencilURL, strings.Replace(stencilReturn, "54547", "54548", 1), false},
		{"状态缺失", "stencil", stencilURL, "http://127.0.0.1:54547/callback?code=test", false},
		{"重复状态", "stencil", stencilURL, stencilReturn + "&state=nonce", false},
		{"内嵌状态", "stencil", stencilURL, strings.Replace(stencilReturn, "test-only", "test%23other", 1), false},
		{"裸授权码", "stencil", stencilURL, "test-only", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.True(t, validAuthorization(tc.provider, tc.link))
			assert.Equal(t, tc.valid, validCallback(tc.provider, tc.link, tc.input))
		})
	}
	for _, link := range []string{
		strings.Replace(stencilURL, "https://", "http://", 1),
		strings.Replace(stencilURL, "stencil.so", "stencil.so.attacker.example", 1),
		strings.Replace(stencilURL, "127.0.0.1", "example.org", 1),
		strings.Replace(stencilURL, "state=nonce&", "", 1),
		stencilURL + "&redirect_uri=http://localhost:1234/callback",
		stencilURL + "&access_token=test-only",
	} {
		assert.False(t, validAuthorization("stencil", link), "授权链接 %q", link)
	}
}

func TestLoginMismatchedInput(t *testing.T) {
	l, changes := loginFixture(t, "mismatch")
	flow, err := l.begin(t.Context(), "stencil")
	require.Error(t, err)
	assert.Empty(t, flow.URL)
	assert.Zero(t, changes.Load())
}

func TestLoginRejectsInvalidCommands(t *testing.T) {
	l, _ := loginFixture(t, "invalid")
	_, err := l.begin(t.Context(), "unknown")
	assert.ErrorIs(t, err, errInvalid)
	assert.ErrorIs(t, l.setKey(t.Context(), "  "), errInvalid)
	assert.ErrorIs(t, l.setKey(t.Context(), "first\nsecond"), errInvalid)
	assert.ErrorIs(t, l.logout(t.Context(), "openai-codex-device", 42), errInvalid)
	assert.ErrorIs(t, l.logout(t.Context(), "anthropic", 0), errInvalid)
}

func TestLoginRPCFailureIsPrivate(t *testing.T) {
	l, changes := loginFixture(t, "fail")
	flow, err := l.begin(t.Context(), "stencil")
	require.NoError(t, err)
	got, err := l.submit(t.Context(), flow.ID, stencilReturn)
	require.NoError(t, err)
	assert.Equal(t, "failed", got.State)
	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "test-only")
	err = l.setKey(t.Context(), "test-only")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "test-only")
	assert.Zero(t, changes.Load())
}
