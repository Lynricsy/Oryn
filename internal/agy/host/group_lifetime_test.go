//go:build linux || darwin

package host

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// 模拟读到旧进程状态后才执行的停止请求。进程号即使指向活的测试组，也不能误杀。
func TestLateStopSparesReusedGroup(t *testing.T) {
	bin, _ := newFakeAgy(t, "")
	h := testHost(t, bin, Options{})
	p, err := h.startProc("/bin/true")
	require.NoError(t, err)
	defer p.Stdout.Close()
	<-p.Done()
	cmd := exec.Command("cat")
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	procgroup.Set(cmd)
	require.NoError(t, cmd.Start())
	p.pid = cmd.Process.Pid
	p.done = make(chan struct{})
	p.Kill()
	_ = in.Close()
	require.NoError(t, cmd.Wait(), "迟到的停止不应结束复用组号的新程序")
}
