//go:build linux

package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 收紧只管这一个线程和它启动的子进程：名单外读不到、写不了，进程的其它线程照常。
func TestRestrictThread(t *testing.T) {
	if abi, err := Probe(); err != nil || abi < 2 {
		t.Skip("需要 Landlock ABI ≥ 2")
	}
	dir := t.TempDir()
	for _, d := range []string{"mine", "shared", "other"} {
		require.NoError(t, os.Mkdir(filepath.Join(dir, d), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, d, "f"), []byte(d), 0o644))
	}
	path := func(p string) string { return filepath.Join(dir, p) }
	cat, err := exec.LookPath("cat")
	require.NoError(t, err)

	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread() // 不解锁：线程随 goroutine 结束
		if !assert.NoError(t, RestrictThread([]string{path("mine"), "/dev/null"}, []string{path("shared"), path("missing")}, []string{"/usr", "/lib", "/lib64", "/bin", "/etc"})) {
			return
		}
		assert.NoError(t, os.WriteFile(path("mine/new"), nil, 0o644))
		_, err := os.ReadFile(path("shared/f"))
		assert.NoError(t, err)
		assert.ErrorIs(t, os.WriteFile(path("shared/f"), nil, 0o644), os.ErrPermission, "只读")
		_, err = os.ReadFile(path("other/f"))
		assert.ErrorIs(t, err, os.ErrPermission)
		_, err = os.ReadDir(dir)
		assert.ErrorIs(t, err, os.ErrPermission, "列不出旁边有哪些目录")
		out, err := exec.Command(cat, path("shared/f")).Output()
		assert.NoError(t, err)
		assert.Equal(t, "shared", string(out))
		assert.Error(t, exec.Command(cat, path("other/f")).Run(), "子进程受同样的限制")
	}()
	<-done
	b, err := os.ReadFile(path("other/f"))
	require.NoError(t, err, "别的线程不受影响")
	assert.Equal(t, "other", string(b))
}

// 分别收紧的两个进程互相读不到环境变量：协调宿主里每个 Bot 的凭据都在各自的环境里。
func TestRestrictThreadHidesEnviron(t *testing.T) {
	if abi, err := Probe(); err != nil || abi < 2 {
		t.Skip("需要 Landlock ABI ≥ 2")
	}
	sleep, err := exec.LookPath("sleep")
	require.NoError(t, err)
	restricted := func(f func()) {
		done := make(chan struct{})
		go func() {
			defer close(done)
			runtime.LockOSThread() // 不解锁：线程随 goroutine 结束
			if assert.NoError(t, RestrictThread([]string{"/dev/null"}, []string{"/proc"}, []string{"/usr", "/lib", "/lib64", "/bin", "/etc"})) {
				f()
			}
		}()
		<-done
	}
	cmd := exec.Command(sleep, "60")
	cmd.Env = []string{"TOKEN=secret"}
	restricted(func() { assert.NoError(t, cmd.Start()) })
	require.NotNil(t, cmd.Process)
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	environ := fmt.Sprintf("/proc/%d/environ", cmd.Process.Pid)
	// 刚 exec 完的一瞬间还是空的
	require.Eventually(t, func() bool {
		b, err := os.ReadFile(environ)
		return err == nil && strings.Contains(string(b), "TOKEN=secret")
	}, 5*time.Second, time.Millisecond, "没收紧的一方读得到")
	restricted(func() {
		_, err := os.ReadFile(environ)
		assert.ErrorIs(t, err, os.ErrPermission)
	})
}
