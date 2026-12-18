package providerlogin

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// 替身只提供 Core 对外的就绪协议，进程的启动、异常退出、回收和文件权限均走真实路径。
func testHost(t *testing.T, script string) *host {
	t.Helper()
	if goruntime.GOOS == "windows" {
		t.Skip("此进程测试需要 POSIX shell")
	}
	path := filepath.Join(t.TempDir(), "omp")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	h := newHost(t.TempDir(), path)
	t.Cleanup(h.close)
	return h
}

func TestHostIsolatedAndScoped(t *testing.T) {
	t.Setenv("STENCIL_API_KEY", "parent")
	t.Setenv("OMP_AUTH_BROKER_TOKEN", "parent")
	h := testHost(t, `
test "$PWD" = "$HOME"
test "$PI_CODING_AGENT_DIR" = "$HOME/.omp/agent"
test -z "${STENCIL_API_KEY:-}"
test "$OMP_AUTH_BROKER_SNAPSHOT_TTL_MS" = 0
case "$1" in
  auth-broker)
    test -z "${OMP_AUTH_BROKER_TOKEN:-}"
    : > "$PI_CODING_AGENT_DIR/agent.db"
    echo test-only > .omp/auth-broker.token
    echo '{"message":"auth-broker listening","url":"http://127.0.0.1:1234"}' ;;
  auth-gateway)
    test "$OMP_AUTH_BROKER_URL" = http://127.0.0.1:1234
    test "$OMP_AUTH_BROKER_TOKEN" = test-only
    echo test-only > .omp/auth-gateway.token
    cp "${4#--clients=}" policies
    echo 'auth-gateway listening on http://127.0.0.1:5678' ;;
  rpc)
    test "$OMP_AUTH_BROKER_URL" = http://127.0.0.1:1234
    test "$OMP_AUTH_BROKER_TOKEN" = test-only
    exit 0 ;;
esac
exec sleep 60
`)
	if h.exists() {
		t.Fatal("empty HOME reported as an existing credential store")
	}
	if err := os.Chmod(h.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var calls sync.WaitGroup
	var results [8]*runtime
	for i := range results {
		calls.Go(func() {
			rt, err := h.get(ctx)
			if err != nil {
				t.Error(err)
			}
			results[i] = rt
		})
	}
	calls.Wait()
	rt := results[0]
	if rt == nil || !h.exists() {
		t.Fatal("no runtime or credential store")
	}
	for _, other := range results {
		if other != rt {
			t.Fatal("concurrent calls started separate runtimes")
		}
	}
	if err := h.command(rt, "rpc").Run(); err != nil {
		t.Fatalf("RPC did not receive an isolated broker environment: %v", err)
	}
	for _, dir := range []string{".", ".omp", ".omp/agent"} {
		if info, err := os.Stat(filepath.Join(h.dir, dir)); err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("%s must be private: %v", dir, err)
		}
	}
	data, err := os.ReadFile(filepath.Join(h.dir, "policies"))
	if err != nil {
		t.Fatal(err)
	}
	var policies map[string]struct {
		TokenSHA256 string          `json:"tokenSha256"`
		Models      []string        `json:"models"`
		Accounts    json.RawMessage `json:"accounts"`
	}
	if err := json.Unmarshal(data, &policies); err != nil {
		t.Fatal(err)
	}
	if len(policies) != 3 {
		t.Fatalf("expected exactly three client policies, got %d", len(policies))
	}
	seen := map[string]bool{}
	for _, provider := range []string{"stencil", "openai-codex", "anthropic"} {
		key := rt.gatewayTokens[provider]
		policy := policies[provider]
		if key == "" || seen[key] || strings.Contains(string(data), key) || policy.TokenSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(key))) {
			t.Fatalf("%s needs a distinct bearer stored only as its digest", provider)
		}
		seen[key] = true
		if len(policy.Models) != 1 || policy.Models[0] != provider+"/*" || policy.Accounts != nil {
			t.Fatalf("client for %s must allow exactly this provider across all accounts", provider)
		}
	}
	h.close()
	if _, err := h.get(ctx); err == nil {
		t.Fatal("closed host restarted")
	}
}

func TestHostRestartAfterGatewayExit(t *testing.T) {
	h := testHost(t, `
if [ "$1" = auth-broker ]; then
    echo test-only > .omp/auth-broker.token
    echo '{"message":"auth-broker listening","url":"http://127.0.0.1:1234"}'
    exec sleep 60
fi
echo test-only > .omp/auth-gateway.token
if [ -p crash ]; then
    echo 'auth-gateway listening on http://127.0.0.1:5679'
    exec sleep 60
fi
mkfifo crash
echo 'auth-gateway listening on http://127.0.0.1:5678'
read -r _ < crash
exit 1
`)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	first, err := h.get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	done := h.active.done
	h.mu.Unlock()
	if err := os.WriteFile(filepath.Join(h.dir, "crash"), []byte("exit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("broker still running after gateway crash")
	}
	second, err := h.get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if second.gateway != "http://127.0.0.1:5679" || first.gatewayTokens["stencil"] == second.gatewayTokens["stencil"] {
		t.Fatal("gateway endpoint and bearer must be replaced after a crash")
	}
}

func TestHostCancelDuringStartup(t *testing.T) {
	h := testHost(t, `
echo '{"message":"auth-broker listening","url":"http://127.0.0.1:1234@elsewhere.invalid"}'
exec sleep 60
`)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := h.get(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("caller should time out waiting for a loopback address, got %v", err)
	}
	done := make(chan struct{})
	go func() {
		h.close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("host shutdown blocked on a pending startup")
	}
}

// 设置 ORYN_TEST_PROVIDER_OMP 为钉住的 Core 路径可跑本机冒烟。空 HOME 不导入任何真实账户。
func TestHostPinnedCore(t *testing.T) {
	path := os.Getenv("ORYN_TEST_PROVIDER_OMP")
	if path == "" {
		t.Skip("set ORYN_TEST_PROVIDER_OMP to run with pinned Core")
	}
	h := newHost(t.TempDir(), path)
	t.Cleanup(h.close)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	rt, err := h.get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !h.exists() {
		t.Fatal("broker did not create the isolated credential store")
	}
	request := func(url, token string, want int) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		if res.StatusCode != want {
			t.Fatalf("%s got %d, want %d", req.URL.Path, res.StatusCode, want)
		}
		return res
	}
	request(rt.broker+"/v1/snapshot", rt.brokerToken, http.StatusOK)
	request(rt.gateway+"/v1/models", "invalid", http.StatusUnauthorized)
	for _, provider := range []string{"stencil", "openai-codex", "anthropic"} {
		res := request(rt.gateway+"/v1/models", rt.gatewayTokens[provider], http.StatusOK)
		var list struct{ Data []struct{ ID string } }
		if err := json.NewDecoder(res.Body).Decode(&list); err != nil || list.Data == nil {
			t.Fatalf("%s invalid catalog: %v", provider, err)
		}
		for _, model := range list.Data {
			if !strings.HasPrefix(model.ID, provider+"/") {
				t.Fatalf("%s returned a model for a different provider", provider)
			}
		}
		t.Logf("%s /v1/models returned HTTP 200, %d models", provider, len(list.Data))
		if provider != "stencil" {
			request(rt.gateway+"/v1/spotlight", rt.gatewayTokens[provider], http.StatusForbidden)
		}
	}
	for _, name := range []string{"auth-broker.token", "auth-gateway.token"} {
		if _, err := os.Stat(filepath.Join(h.dir, ".omp", name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left on disk", name)
		}
	}
}
