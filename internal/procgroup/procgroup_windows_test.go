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

// Windows 持有独立句柄，组长被回收后仍能清理它留下的后代。
func TestGroupKillAfterWait(t *testing.T) {
	cmd, g, grandchild := startHelper(t, "leave")
	require.NoError(t, cmd.Wait())
	require.True(t, Alive(grandchild))
	_ = g.Kill()
	gone(t, grandchild)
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
	t.Skipf("2 分钟内没有进程分到 pid %d；认后代的规则由 TestDescendants 证明", pid)
	return nil
}

// 只有不早于父进程创建的才是它的子进程；中间进程没有了的话接不上，另一棵树上的不算。
func TestDescendants(t *testing.T) {
	root := process{pid: 40, ppid: 4, created: 100}
	child, grandchild := process{pid: 44, ppid: 40, created: 100}, process{pid: 48, ppid: 44, created: 130}
	all := []process{
		{pid: 0}, {pid: 4, created: 1}, root, grandchild, child,
		{pid: 60, ppid: 40, created: 50}, // pid 40 从前的主人留下的
		{pid: 64, ppid: 60, created: 120},
		{pid: 68, ppid: 44, created: 90}, // pid 44 从前的主人留下的
		{pid: 72, ppid: 56, created: 140},
	}
	assert.Equal(t, []process{child, grandchild}, descendants(root, all))
	assert.Empty(t, descendants(process{pid: 4, created: 1}, nil))
}

// 快照之后 pid 换了主人的不结束。
func TestTerminateExact(t *testing.T) {
	cmd, g, _ := startHelper(t, "parent")
	t.Cleanup(func() { _ = g.Kill(); _ = cmd.Wait() })
	created, err := createdAt(g.h)
	require.NoError(t, err)
	terminateExact(process{pid: uint32(cmd.Process.Pid), created: created - 1})
	assert.True(t, Alive(cmd.Process.Pid))
	terminateExact(process{pid: uint32(cmd.Process.Pid), created: created})
	gone(t, cmd.Process.Pid)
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
