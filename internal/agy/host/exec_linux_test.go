//go:build linux

package host

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/childproc"
	"github.com/Lynricsy/Oryn/internal/sandbox"
)

// sandboxedRun 经真正的 agy-exec（测试二进制扮演 orynd）运行 bin args…，返回合并的输出与退出错误。
func sandboxedRun(t *testing.T, h *Host, bin string, args ...string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd, err := h.command(ctx, bin, args...)
	require.NoError(t, err)
	cmd.Env = append(cmd.Env, agyExecHelperEnv+"=1")
	var out limitedBuffer
	out.max = 1 << 20
	cmd.Stdout, cmd.Stderr = &out, &out
	waited, err := childproc.StartKeepDescendants(cmd)
	require.NoError(t, err)
	err = <-waited
	return out.String(), err
}

// 不是 root 时：agy-exec 不换账号，但 Landlock 文件白名单生效（<dir>/gemini 可读写，白名单外的文件读不到），
// ABI ≥ 4 时 TCP 只能连出口代理的端口。
func TestAgyExecSandbox(t *testing.T) {
	abi, err := sandbox.Probe()
	if err != nil || abi < 1 {
		t.Skipf("Landlock 不可用：%v", err)
	}
	if os.Geteuid() == 0 {
		t.Skip("root 下 agy-exec 要换到专用账号，本测试只覆盖非 root")
	}
	t.Logf("Landlock ABI %d", abi)
	cfg := Config{Dir: t.TempDir(), AllowHosts: []string{"*.googleapis.com"}}
	h, err := New(cfg, Options{Exe: os.Args[0]})
	require.NoError(t, err)
	t.Cleanup(func() { _ = h.Close() })
	require.NoError(t, h.Usable())
	rep := h.Check()
	assert.True(t, rep.RestrictPaths)
	assert.False(t, rep.SwitchUser)
	assert.Equal(t, abi >= 4, rep.RestrictConnect)

	require.NoError(t, h.prepare(sameUser))
	inside := filepath.Join(h.GeminiDir(), "inside.txt")
	require.NoError(t, os.WriteFile(inside, []byte("inside-ok\n"), 0o600))
	secret := filepath.Join(t.TempDir(), "secret.txt")
	require.NoError(t, os.WriteFile(secret, []byte("leaked\n"), 0o600))

	cat, err := exec.LookPath("cat")
	require.NoError(t, err)
	out, err := sandboxedRun(t, h, cat, inside, secret)
	require.Error(t, err, "读白名单外的文件失败，cat 非零退出")
	assert.Contains(t, out, "inside-ok")
	assert.NotContains(t, out, "leaked")
	assert.Contains(t, strings.ToLower(out), "permission denied")

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("没有 bash，跳过写文件与网络的检查")
	}
	out, err = sandboxedRun(t, h, bash, "-c", fmt.Sprintf(`echo w > %q && echo wrote; echo x > %q`, filepath.Join(h.workRoot(), "w"), filepath.Join(filepath.Dir(secret), "x")))
	require.Error(t, err)
	assert.Contains(t, out, "wrote", "工作目录可写")
	assert.Contains(t, strings.ToLower(out), "permission denied", "白名单外不能写")

	if abi < 4 {
		return
	}
	other, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })
	otherPort := other.Addr().(*net.TCPAddr).Port
	out, err = sandboxedRun(t, h, bash, "-c", fmt.Sprintf(
		`(exec 3<>/dev/tcp/127.0.0.1/%d) && echo proxy-ok; (exec 3<>/dev/tcp/127.0.0.1/%d) && echo other-ok; true`,
		h.Proxy().Port(), otherPort))
	require.NoError(t, err, out)
	assert.Contains(t, out, "proxy-ok", "出口代理的端口能连")
	assert.NotContains(t, out, "other-ok", "别的端口连不上")
}

// 以非 root 身份要求换到别的 uid：agy-exec 拒绝并以 ExecExitCode 退出。
func TestAgyExecRefusesForeignUID(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("非 root 才能验证")
	}
	a := ExecArgs{UID: os.Geteuid() + 1, GID: os.Getegid(), Port: 1, Argv: []string{"/bin/true"}}
	cmd := exec.Command(os.Args[0], a.Args()[1:]...)
	cmd.Env = append(os.Environ(), agyExecHelperEnv+"=1")
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	require.ErrorAs(t, err, &ee)
	assert.Equal(t, ExecExitCode, ee.ExitCode())
	assert.Contains(t, string(out), "不能切换到 uid")
}
