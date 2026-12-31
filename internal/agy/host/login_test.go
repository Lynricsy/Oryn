package host

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
)

// 登录：取出授权地址，授权码写进 agy 的 stdin，agy 成功退出后登录结束、名额释放；同一时刻只允许一次。
func TestLoginSuccess(t *testing.T) {
	bin, dir := newFakeAgy(t, "")
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	h := testHost(t, bin, Options{Now: func() time.Time { return now }})

	ctx, cancel := context.WithCancel(t.Context())
	l, err := h.BeginLogin(ctx)
	cancel() // 请求结束不能中断后续等待授权码的登录进程。
	require.NoError(t, err)
	assert.Equal(t, "https://accounts.google.com/o/oauth2/v2/auth?client_id=x&state=y", l.URL)
	assert.Equal(t, now.Add(10*time.Minute), l.ExpiresAt)
	assert.Len(t, l.ID, 32)
	assert.Same(t, l, h.ActiveLogin())
	assert.Contains(t, lines(t, filepath.Join(dir, "calls")), "acp_--login_--gemini-dir_"+h.GeminiDir())

	_, err = h.BeginLogin(context.Background())
	assert.ErrorIs(t, err, agyapi.ErrLoginBusy, "同一时刻只允许一次登录")

	assert.ErrorContains(t, l.Submit(context.Background(), " \n"), "授权码不能为空")
	require.NoError(t, l.Submit(context.Background(), "  good-code "))
	code, err := os.ReadFile(filepath.Join(dir, "code"))
	require.NoError(t, err)
	assert.Equal(t, "good-code\n", string(code), "去掉首尾空白后加换行写进 stdin")
	eventually(t, time.Second, func() bool { return h.ActiveLogin() == nil }, "登录结束后释放名额")
	assert.ErrorIs(t, l.Submit(context.Background(), "good-code"), agyapi.ErrLoginBusy, "已提交过的登录不能再提交")

	l2, err := h.BeginLogin(context.Background())
	require.NoError(t, err, "上一次结束后可以重新登录")
	l2.Cancel()
}

// 授权码被拒：错误码 invalid_code，文案里带 agy 的原因但不含授权码本身；登录随之结束。
func TestLoginRejectedCode(t *testing.T) {
	bin, _ := newFakeAgy(t, "")
	h := testHost(t, bin, Options{})
	l, err := h.BeginLogin(context.Background())
	require.NoError(t, err)
	err = l.Submit(context.Background(), "secret-123")
	e, ok := agyapi.AsError(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, "invalid_code", e.Code)
	assert.Contains(t, e.Message, "invalid_grant")
	assert.NotContains(t, e.Message, "secret-123", "授权码不进错误文案")
	eventually(t, time.Second, func() bool { return h.ActiveLogin() == nil }, "失败的登录也释放名额")
}

// 取消后再提交 → ErrLoginNotFound；进程被结束。
func TestLoginCancel(t *testing.T) {
	bin, _ := newFakeAgy(t, "")
	h := testHost(t, bin, Options{})
	l, err := h.BeginLogin(context.Background())
	require.NoError(t, err)
	l.Cancel()
	select {
	case <-l.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("取消后 agy 应被结束")
	}
	assert.Nil(t, h.ActiveLogin())
	assert.ErrorIs(t, l.Submit(context.Background(), "good-code"), agyapi.ErrLoginNotFound)
}

// 不支持 `acp --login` 的旧 agy：没打印地址就退出，报「太旧」。
func TestLoginOldAgy(t *testing.T) {
	bin, _ := newFakeAgy(t, "login-old")
	h := testHost(t, bin, Options{})
	_, err := h.BeginLogin(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "太旧")
	assert.Nil(t, h.ActiveLogin())
}

// 地址提取：只在完整的行里找（拆成两次写入的地址不会交出半截），去掉紧跟的引号与标点。
func TestLoginOutputURL(t *testing.T) {
	o := &loginOutput{found: make(chan string, 1)}
	_, _ = o.Write([]byte(`Open "https://accounts.google.com/o/oauth2/auth?a=1&b=`))
	select {
	case u := <-o.found:
		t.Fatalf("半截地址 %q 不该交出", u)
	default:
	}
	_, _ = o.Write([]byte("2&c=3\" in a browser.\n"))
	assert.Equal(t, "https://accounts.google.com/o/oauth2/auth?a=1&b=2&c=3", <-o.found)
}
