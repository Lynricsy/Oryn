//go:build linux || darwin

package procgroup

import (
	"bytes"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 把一个仍在运行的测试组交还给调用者，模拟组号归了别人。即使号码能命中，
// 迟到的停止也不得再发信号；以进程收到 EOF 后正常退出为准，不能只检查 pid 存在。
func TestClosedGroupSparesLiveProcess(t *testing.T) {
	cmd := exec.Command("cat")
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	Set(cmd)
	require.NoError(t, cmd.Start())
	g := Open(cmd.Process)
	g.Close()
	assert.ErrorIs(t, g.Kill(), os.ErrProcessDone)
	_ = in.Close()
	assert.NoError(t, cmd.Wait())
}

// 组长已退出但后代持有输出管道：等到 cmd.Wait 返回再清理会卡住或报 ErrWaitDelay。
func TestGroupWaitBeforePipeDrain(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "sleep 60 & echo $!")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.WaitDelay = time.Second
	g, err := Start(cmd)
	require.NoError(t, err)
	err = g.Wait(cmd)
	pid, parseErr := strconv.Atoi(strings.TrimSpace(out.String()))
	require.NoError(t, parseErr)
	gone(t, pid)
	require.NoError(t, err)
	assert.ErrorIs(t, cmd.Cancel(), os.ErrProcessDone)
	assert.ErrorIs(t, g.Terminate(), os.ErrProcessDone)
}

func TestGroupWaitInterrupted(t *testing.T) {
	cmd, g, grandchild := startHelper(t, "parent")
	interrupted := false
	err := g.wait(cmd, func(int) error {
		if !interrupted {
			interrupted = true
			return syscall.EINTR
		}
		return syscall.EMFILE
	})
	assert.ErrorIs(t, err, syscall.EMFILE)
	gone(t, grandchild)
	assert.ErrorIs(t, g.Kill(), os.ErrProcessDone)
}
