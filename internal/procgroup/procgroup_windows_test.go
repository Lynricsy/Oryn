package procgroup

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

func init() {
	// 与父进程同一个控制台的孙进程活着时，父进程的 pid 一直不放，等不到别的进程来占
	detach = func(c *exec.Cmd) {
		c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS}
	}
}

// occupy 反复拉起再结束进程，直到有一个分到 pid。拉起的都挂起着不运行，只占号。
func occupy(t *testing.T, pid int) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	began := time.Now()
	for n := 1; time.Since(began) < 2*time.Minute; n++ {
		c := exec.Command(exe)
		c.Env = append(os.Environ(), helperEnv+"=sleep")
		Set(c)
		c.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
		require.NoError(t, c.Start())
		if c.Process.Pid == pid {
			t.Logf("第 %d 个进程分到 pid %d，用了 %s", n, pid, time.Since(began))
			t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
			return c
		}
		_ = c.Process.Kill()
		_ = c.Wait()
	}
	t.Fatalf("2 分钟内没有进程分到 pid %d", pid)
	return nil
}

// pid 换了主人：按从前的主人去结束，不会动到现在的进程；结束现在的进程，也不会动到从前的主人留下的子进程——它记着的父 pid
// 与现在的进程相同，只有创建时间更早。
func TestKillSparesReusedPID(t *testing.T) {
	former, old, orphan := startHelper(t, "leave")
	t.Cleanup(func() { _ = Kill(orphan) })
	require.NoError(t, former.Wait())
	old.Close()

	now := occupy(t, former.Process.Pid)
	require.True(t, Alive(orphan), "孤儿进程自己退出了，下面证明不了什么")
	assert.ErrorIs(t, old.Kill(), os.ErrProcessDone)
	assert.ErrorIs(t, KillProcess(former.Process), os.ErrProcessDone)
	assert.True(t, Alive(now.Process.Pid), "结束了占用旧 pid 的别的进程")

	g := Open(now.Process)
	defer g.Close()
	require.NoError(t, g.Kill())
	_ = now.Wait()
	assert.False(t, Alive(now.Process.Pid))
	assert.True(t, Alive(orphan), "结束了 pid 从前的主人留下的进程")
}
