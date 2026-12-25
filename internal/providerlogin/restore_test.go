package providerlogin

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 控制面启动时 Core 头一次没起来：不用打开设置页，登录过的提供商自己恢复。
func TestRestoreRetriesUntilCoreAnswers(t *testing.T) {
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"credentials":[{"id":1,"provider":"stencil","credential":{"type":"api_key"}}]}`))
	}))
	defer broker.Close()
	h := testHost(t, `
if [ ! -e failed ]; then : > failed; exit 1; fi
case "$1" in
  auth-broker)
    echo test-only > .omp/auth-broker.token
    echo '{"message":"auth-broker listening","url":"`+broker.URL+`"}' ;;
  auth-gateway)
    echo test-only > .omp/auth-gateway.token
    echo 'auth-gateway listening on http://127.0.0.1:5678' ;;
esac
exec sleep 60
`)
	applied := make(chan struct{}, 4)
	s := New(h.dir, h.ompPath, func() { applied <- struct{}{} })
	s.retryAfter = 10 * time.Millisecond
	defer s.Close()
	agent := filepath.Join(h.dir, ".omp", "agent")
	require.NoError(t, os.MkdirAll(agent, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(agent, "agent.db"), nil, 0o600))

	s.Restore()
	require.Empty(t, s.Active(), "头一次读取失败")
	select {
	case <-applied:
	case <-time.After(20 * time.Second):
		t.Fatal("没有自动恢复")
	}
	require.Equal(t, []string{"stencil"}, s.Active())
}
