package orbs

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/egress"
)

// openEgress 把一条内存连接当作 egress 流交给 serveEgress，返回客户端一端。
func openEgress(t *testing.T, s *Service, orbID string) net.Conn {
	t.Helper()
	cli, srv := net.Pipe()
	_ = cli.SetDeadline(time.Now().Add(10 * time.Second))
	var wg sync.WaitGroup
	wg.Go(func() { s.serveEgress(orbID, srv, true, nil) })
	t.Cleanup(func() {
		_ = cli.Close()
		// 拒绝连接后还要读全局额度写日志，等它返回再恢复额度。
		wg.Wait()
	})
	return cli
}

// readStatus 发一个请求（可为空，只读应答）并读出应答状态码。
func readStatus(t *testing.T, c net.Conn, req string) int {
	t.Helper()
	if req != "" {
		go func() { _, _ = io.WriteString(c, req) }()
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}

// orbStreams 返回 orb 代理在用的流数。
func orbStreams(s *Service, orbID string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if es := s.egress[orbID]; es != nil {
		return es.streams.n.Load()
	}
	return -1
}

// egress 流的每 orb 与全局额度：超额的流直接收到 503；占着额度的流关闭后额度归还；orb 的代理关闭时全部归还。
func TestEgressStreamAdmission(t *testing.T) {
	oldPer, oldGlobal := egressStreamsPerOrb, egressStreamsGlobal
	egressStreamsPerOrb = 2
	egressStreamsGlobal = &egressBudget{max: 3}
	t.Cleanup(func() { egressStreamsPerOrb, egressStreamsGlobal = oldPer, oldGlobal })
	s := &Service{egress: map[string]*egressServer{}, policies: map[string]egress.Policy{}}
	t.Cleanup(func() { s.closeEgress("a"); s.closeEgress("b") })

	// 两条流占满 orb a 的额度（不发请求，只占着连接）
	a1 := openEgress(t, s, "a")
	openEgress(t, s, "a")
	require.Eventually(t, func() bool { return orbStreams(s, "a") == 2 }, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, http.StatusServiceUnavailable, readStatus(t, openEgress(t, s, "a"), ""), "超出每 orb 额度")

	// orb b 占到最后一份全局额度后，b 的下一条超出全局额度
	b1 := openEgress(t, s, "b")
	require.Eventually(t, func() bool { return egressStreamsGlobal.n.Load() == 3 }, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, http.StatusServiceUnavailable, readStatus(t, openEgress(t, s, "b"), ""), "超出全局额度")
	assert.EqualValues(t, 1, orbStreams(s, "b"), "被拒的流不占额度")

	// 正常请求照常处理并在应答后关闭（runner 的 git 路径回 403），关闭后额度归还
	_ = b1.Close()
	require.Eventually(t, func() bool { return egressStreamsGlobal.n.Load() == 2 }, 5*time.Second, 5*time.Millisecond)
	b2 := openEgress(t, s, "b")
	assert.Equal(t, http.StatusForbidden, readStatus(t, b2, "GET /git/x HTTP/1.1\r\nHost: oryn-egress\r\nConnection: close\r\n\r\n"))
	require.Eventually(t, func() bool { return egressStreamsGlobal.n.Load() == 2 }, 5*time.Second, 5*time.Millisecond)

	// 客户端断开占着的流：orb a 的额度归还
	_ = a1.Close()
	require.Eventually(t, func() bool { return orbStreams(s, "a") == 1 }, 5*time.Second, 5*time.Millisecond)

	// 关闭 orb a 的代理：剩下的流被关闭，额度归还
	s.closeEgress("a")
	require.Eventually(t, func() bool { return egressStreamsGlobal.n.Load() == 0 }, 5*time.Second, 5*time.Millisecond)
}
