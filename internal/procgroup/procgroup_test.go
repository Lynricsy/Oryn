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

// 测试二进制自身充当子进程：helperEnv=parent 时再拉起一个 helperEnv=sleep 的孙进程，把孙进程 pid 打到 stdout 后一直睡。
const helperEnv = "PROCGROUP_TEST_HELPER"

func TestMain(m *testing.M) {
	switch os.Getenv(helperEnv) {
	case "parent":
		exe, _ := os.Executable()
		c := exec.Command(exe)
		c.Env = append(os.Environ(), helperEnv+"=sleep")
		if err := c.Start(); err != nil {
			os.Exit(1)
		}
		fmt.Println(c.Process.Pid)
		time.Sleep(time.Minute)
		os.Exit(0)
	case "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Kill 结束的是整棵进程树：组长与它派生的孙进程都不能存活。
func TestKillTakesDescendants(t *testing.T) {
	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), helperEnv+"=parent")
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	Set(cmd)
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = Kill(cmd.Process.Pid); _ = cmd.Wait() })

	line, err := bufio.NewReader(out).ReadString('\n')
	require.NoError(t, err)
	grandchild, err := strconv.Atoi(strings.TrimSpace(line))
	require.NoError(t, err)
	require.True(t, Alive(grandchild))

	require.NoError(t, Kill(cmd.Process.Pid))
	_ = cmd.Wait()
	assert.False(t, Alive(cmd.Process.Pid), "组长仍在运行")
	assert.Eventually(t, func() bool { return !Alive(grandchild) }, 5*time.Second, 20*time.Millisecond, "孙进程 %d 仍在运行", grandchild)
}
