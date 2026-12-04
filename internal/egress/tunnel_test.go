package egress

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// connectTo 经 srv 建一条到 target 的隧道，返回状态码与连接（200 时已可读写）。
func connectTo(t *testing.T, srv *httptest.Server, target string) (int, io.ReadWriter) {
	t.Helper()
	code, br, conn := rawProxy(t, srv.URL, fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target))
	return code, struct {
		io.Reader
		io.Writer
	}{br, conn}
}

// 每个代理的隧道额度：超额 503（不拨号）；客户端关掉一条后额度归还；代理 Close 回收全部隧道并不再接受新的。
func TestTunnelLimitReleaseAndClose(t *testing.T) {
	echo := echoServer(t)
	base := tunnelsGlobal.InUse()
	h := NewHandler("orb-x", fakeR{pol: Policy{NoGit: true, Web: &WebPolicy{AllowHosts: []string{"127.0.0.1"}}}})
	h.tunnels.Max = 2
	srv := httptest.NewServer(h)
	defer srv.Close()

	code, _, c1 := rawProxy(t, srv.URL, fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", echo, echo))
	require.Equal(t, http.StatusOK, code)
	code, rw2 := connectTo(t, srv, echo)
	require.Equal(t, http.StatusOK, code)
	code, _ = connectTo(t, srv, echo)
	assert.Equal(t, http.StatusServiceUnavailable, code, "超出每代理额度")
	assert.Equal(t, 2, h.tunnels.Count())
	assert.Equal(t, base+2, tunnelsGlobal.InUse())

	_ = c1.Close()
	require.Eventually(t, func() bool { return h.tunnels.Count() == 1 }, 5*time.Second, 10*time.Millisecond, "客户端关闭后归还额度")
	code, rw3 := connectTo(t, srv, echo)
	require.Equal(t, http.StatusOK, code, "额度归还后可再建")

	h.Close()
	for _, rw := range []io.ReadWriter{rw2, rw3} {
		_, err := io.ReadAll(rw)
		assert.NoError(t, err, "代理关闭时隧道被关掉（读到 EOF 而不是超时）")
	}
	assert.Zero(t, h.tunnels.Count())
	assert.Equal(t, base, tunnelsGlobal.InUse())
	code, _ = connectTo(t, srv, echo)
	assert.Equal(t, http.StatusServiceUnavailable, code, "关闭后不再接受隧道")
}

// 进程全局额度跨代理生效。
func TestTunnelGlobalLimit(t *testing.T) {
	echo := echoServer(t)
	old := tunnelsGlobal.Max()
	tunnelsGlobal.SetMax(tunnelsGlobal.InUse() + 1)
	t.Cleanup(func() { tunnelsGlobal.SetMax(old) })
	pol := fakeR{pol: Policy{NoGit: true, Web: &WebPolicy{AllowHosts: []string{"127.0.0.1"}}}}
	h1, h2 := NewHandler("orb-a", pol), NewHandler("orb-b", pol)
	s1, s2 := httptest.NewServer(h1), httptest.NewServer(h2)
	defer s1.Close()
	defer s2.Close()
	defer h1.Close()

	code, _ := connectTo(t, s1, echo)
	require.Equal(t, http.StatusOK, code)
	code, _ = connectTo(t, s2, echo)
	assert.Equal(t, http.StatusServiceUnavailable, code, "另一台 orb 也受全局额度约束")
	assert.Zero(t, h2.tunnels.Count())
}

// 两个方向都没有数据超过空闲期限就回收；有数据往来（哪怕只有一个方向）就不回收。
func TestTunnelIdleReclaim(t *testing.T) {
	echo := echoServer(t)
	base := tunnelsGlobal.InUse()
	h := NewHandler("orb-x", fakeR{pol: Policy{NoGit: true, Web: &WebPolicy{AllowHosts: []string{"127.0.0.1"}}}})
	h.tunnels.Idle = 300 * time.Millisecond
	srv := httptest.NewServer(h)
	defer srv.Close()

	code, rw := connectTo(t, srv, echo)
	require.Equal(t, http.StatusOK, code)
	buf := make([]byte, 1)
	for range 10 {
		_, err := rw.Write([]byte("x"))
		require.NoError(t, err)
		_, err = io.ReadFull(rw, buf)
		require.NoError(t, err)
		time.Sleep(100 * time.Millisecond)
	}
	assert.Equal(t, 1, h.tunnels.Count(), "持续有数据（总时长已超空闲期限数倍）不回收")

	start := time.Now()
	_, err := io.ReadAll(rw)
	assert.NoError(t, err, "空闲到期后隧道被关闭")
	assert.Less(t, time.Since(start), 3*time.Second)
	require.Eventually(t, func() bool { return tunnelsGlobal.InUse() == base }, time.Second, 10*time.Millisecond)
	assert.Zero(t, h.tunnels.Count())
}
