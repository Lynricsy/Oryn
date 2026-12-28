package procgroup

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 测试二进制自身充当子进程：helperEnv=parent 时再拉起一个 helperEnv=sleep 的孙进程，把孙进程 pid 打到 stdout 后一直睡；
// leave 同 parent，但随即退出，留下孙进程。
const helperEnv = "PROCGROUP_TEST_HELPER"

// detach 让 leave 留下的孙进程不再牵着父进程（见 procgroup_windows_test.go）。
var detach = func(*exec.Cmd) {}

func TestMain(m *testing.M) {
	switch mode := os.Getenv(helperEnv); mode {
	case "parent", "leave":
		exe, _ := os.Executable()
		c := exec.Command(exe)
		c.Env = append(os.Environ(), helperEnv+"=sleep")
		if mode == "leave" {
			detach(c)
		}
		if err := c.Start(); err != nil {
			os.Exit(1)
		}
		fmt.Println(c.Process.Pid)
		if mode == "parent" {
			time.Sleep(time.Minute)
		}
		os.Exit(0)
	case "sleep":
		time.Sleep(5 * time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// startHelper 以 mode 启动测试二进制，返回它、它的 Group 与它打印的孙进程 pid。
func startHelper(t *testing.T, mode string) (*exec.Cmd, *Group, int) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), helperEnv+"="+mode)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	Set(cmd)
	require.NoError(t, cmd.Start())
	g := Open(cmd.Process)
	t.Cleanup(g.Close)
	line, err := bufio.NewReader(out).ReadString('\n')
	require.NoError(t, err)
	grandchild, err := strconv.Atoi(strings.TrimSpace(line))
	require.NoError(t, err)
	require.True(t, Alive(grandchild))
	return cmd, g, grandchild
}

func gone(t *testing.T, pid int) {
	t.Helper()
	assert.Eventually(t, func() bool { return !Alive(pid) }, 5*time.Second, 20*time.Millisecond, "进程 %d 仍在运行", pid)
}

// 结束的是整棵进程树：组长与它派生的孙进程都不能存活，三种入口都一样。
func TestKillTakesDescendants(t *testing.T) {
	for name, kill := range map[string]func(*exec.Cmd, *Group) error{
		"Kill":        func(c *exec.Cmd, _ *Group) error { return Kill(c.Process.Pid) },
		"KillProcess": func(c *exec.Cmd, _ *Group) error { return KillProcess(c.Process) },
		"Group":       func(_ *exec.Cmd, g *Group) error { return g.Kill() },
	} {
		t.Run(name, func(t *testing.T) {
			cmd, g, grandchild := startHelper(t, "parent")
			require.NoError(t, kill(cmd, g))
			_ = cmd.Wait()
			assert.False(t, Alive(cmd.Process.Pid), "组长仍在运行")
			gone(t, grandchild)
		})
	}
}

// 组长自己退出、已经被 Wait 之后，它留下的后代照样收干净（agent 退出后收拾工具进程走的就是这条路）。
func TestGroupKillAfterWait(t *testing.T) {
	cmd, g, grandchild := startHelper(t, "leave")
	require.NoError(t, cmd.Wait())
	require.True(t, Alive(grandchild))
	_ = g.Kill()
	gone(t, grandchild)
}
