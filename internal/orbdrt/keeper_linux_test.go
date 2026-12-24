package orbdrt

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 旧 orbd 由送进来的 orbd 代为保存：真实的两个进程，同一台 orb 的身份。临时的接管 link、只做保存；不停机而继续使用时叫醒
// 原来的 orbd、自己退出，之后一切如旧。
func TestKeeperTakesOverAndSteps(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(t.TempDir(), "orbd")
	out, err := exec.Command("go", "build", "-o", bin, "github.com/Lynricsy/Oryn/cmd/orbd").CombinedOutput()
	require.NoError(t, err, string(out))
	wsWrite(t, filepath.Join(home, "workspace", ".env"), "SECRET=x\n", 0o600)
	keeper := filepath.Join(home, ".cache", "oryn", "orbd-keeper")
	b, err := os.ReadFile(bin)
	require.NoError(t, err)
	wsWrite(t, keeper, string(b), 0o755)

	cp := newFakeCP(t)
	tok, _ := cp.token.Load().(string)
	old := exec.Command(bin, "run")
	old.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "ORYN_URL=" + cp.srv.URL, "ORYN_ORB_ID=orb-test", "ORYN_ORB_TOKEN=" + tok,
		"ORYN_HOME_ONLY=1", "ORYN_AGENT_BIN=" + fakeompBin, "ORYN_EGRESS_ADDR=127.0.0.1:0", "ORYN_SSH_ADDR=127.0.0.1:0", "ORYN_BROWSER_PROXY_ADDR=127.0.0.1:0"}
	var log bytes.Buffer
	old.Stdout, old.Stderr = &log, &log
	require.NoError(t, old.Start())
	t.Cleanup(func() {
		_ = exec.Command("pkill", "-KILL", "-f", keeper).Run()
		_ = old.Process.Kill()
		_ = old.Wait()
		if t.Failed() {
			t.Log(log.String())
		}
	})
	hello := func(from int, keeper bool) int {
		t.Helper()
		i, _ := cp.waitNotif(t, from, "hello", func(raw json.RawMessage) bool {
			var h apigen.LinkCtlHelloParams
			return json.Unmarshal(raw, &h) == nil && slices.Contains(h.Features, "archive-keeper") == keeper
		})
		return i
	}
	at := hello(0, false)

	o := newOrbHTTP(t, cp, nil)
	cp.mu.Lock()
	replaced := cp.sess
	cp.mu.Unlock()
	resp, body := o.do(http.MethodPost, "/box/exec", nil, bytes.NewReader([]byte(`{"command":"exec \"$HOME/.cache/oryn/orbd-keeper\" keeper","timeoutSec":60}`)), nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.Contains(t, string(body), `"exit":0`)
	at = hello(at+1, true)
	_ = replaced.Close() // 控制面只留最新的 link

	resp, body = o.do(http.MethodGet, "/workspace/export", url.Values{}, nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	var names []string
	for tr := tar.NewReader(bytes.NewReader(body)); ; {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		names = append(names, hdr.Name)
	}
	assert.Contains(t, names, "home/workspace/.env")
	resp, _ = o.do(http.MethodGet, "/fs/list", url.Values{"path": {"~"}}, nil, nil)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "除了保存什么都不做")

	_ = cp.call(t, "resume.run", apigen.LinkCtlSetupRunParams{GitHosts: []string{}, OmpHome: []apigen.LinkCtlOmpHomeFile{}, Env: map[string]string{}}, nil)
	hello(at+1, false)
	require.Eventually(t, func() bool { return exec.Command("pgrep", "-f", keeper).Run() != nil }, 20*time.Second, 50*time.Millisecond, "临时的 orbd 退出")
	resp, body = o.do(http.MethodGet, "/fs/list", url.Values{"path": {"~"}}, nil, nil)
	assert.Equal(t, http.StatusOK, resp.StatusCode, string(body))
}
