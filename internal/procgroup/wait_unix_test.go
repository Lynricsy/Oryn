//go:build linux || darwin

package procgroup

import (
	"bytes"
	"context"
	"io"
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
	assert.ErrorIs(t, g.TerminateOne(), os.ErrProcessDone)
	assert.ErrorIs(t, g.Suspend(), os.ErrProcessDone)
	assert.ErrorIs(t, g.Resume(), os.ErrProcessDone)
	_ = in.Close()
	assert.NoError(t, cmd.Wait())
}

// 组长退出后才放行后代写尾行；分流和合流都必须保留完整输出。
func TestGroupDrainsAfterLeaderExit(t *testing.T) {
	for _, combined := range []bool{false, true} {
		t.Run(strconv.FormatBool(combined), func(t *testing.T) {
			r, w, err := os.Pipe()
			require.NoError(t, err)
			defer r.Close()
			defer w.Close()
			cmd := exec.Command("sh", "-c", `(read line <&3; echo "$line"; echo last >&2) &`)
			cmd.ExtraFiles = []*os.File{r}
			var out, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &stderr
			if combined {
				cmd.Stderr = cmd.Stdout
			}
			cmd.WaitDelay = time.Second
			g, err := Start(cmd)
			require.NoError(t, err)
			_ = r.Close()
			err = g.wait(cmd, true, func(pid int) error {
				if err := waitForExit(pid); err != nil {
					return err
				}
				go func() {
					_, _ = w.WriteString("tail\n")
					_ = w.Close()
				}()
				return nil
			})
			require.NoError(t, err)
			if combined {
				assert.Equal(t, "tail\nlast\n", out.String())
			} else {
				assert.Equal(t, "tail\n", out.String())
				assert.Equal(t, "last\n", stderr.String())
			}
		})
	}
}

// 模拟脱离进程组的写端一直开着，连 SIGKILL 也不会产生 EOF。
func TestStopBoundsDrain(t *testing.T) {
	for _, mode := range []string{"cancel", "kill", "terminate"} {
		t.Run(mode, func(t *testing.T) {
			r, w, err := os.Pipe()
			require.NoError(t, err)
			defer w.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cmd := exec.CommandContext(ctx, "true")
			cmd.Stdout = w
			cmd.WaitDelay = 600 * time.Millisecond
			p := &Pipe{Reader: r, Done: make(chan struct{})}
			g, err := Start(cmd, p)
			require.NoError(t, err)
			go func() {
				defer close(p.Done)
				_, _ = io.Copy(io.Discard, r)
			}()
			exited := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = g.wait(cmd, true, func(pid int) error {
					err := waitForExit(pid)
					if err != syscall.EINTR {
						close(exited)
					}
					return err
				})
			}()
			<-exited
			start := time.Now()
			switch mode {
			case "cancel":
				cancel()
			case "kill":
				_ = g.Kill()
			case "terminate":
				_ = g.Terminate()
			}
			select {
			case <-done:
				elapsed := time.Since(start)
				if mode == "terminate" {
					assert.GreaterOrEqual(t, elapsed, 500*time.Millisecond, "软停不能提前截断排空")
				} else {
					assert.GreaterOrEqual(t, elapsed, 200*time.Millisecond, "强停要留出读取尾部的时间")
					assert.Less(t, elapsed, 500*time.Millisecond, "强停不能等满原始超时")
				}
				assert.True(t, cmd.ProcessState.Success())
				assert.ErrorIs(t, g.Kill(), os.ErrProcessDone)
			case <-time.After(time.Second):
				_ = w.Close()
				<-done
				t.Fatal("组外写端让停止超过了排空期限")
			}
		})
	}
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

func TestKeepBackgroundAfterNonzeroExit(t *testing.T) {
	gate, release, err := os.Pipe()
	require.NoError(t, err)
	defer gate.Close()
	defer release.Close()
	reply, writer, err := os.Pipe()
	require.NoError(t, err)
	defer reply.Close()
	defer writer.Close()
	cmd := exec.CommandContext(t.Context(), "sh", "-c", `cat <&3 >&4 & exit 17`)
	cmd.ExtraFiles = []*os.File{gate, writer}
	var exit *exec.ExitError
	require.ErrorAs(t, RunKeepDescendants(cmd), &exit)
	require.Equal(t, 17, exit.ExitCode())
	_ = writer.Close()
	_, err = release.WriteString("hello")
	require.NoError(t, err)
	_ = release.Close()
	require.NoError(t, reply.SetReadDeadline(time.Now().Add(time.Second)))
	b, err := io.ReadAll(reply)
	require.NoError(t, err)
	require.Equal(t, "hello", string(b))
}

// 独立的写端模拟仍在后台运行的后代。等到上限必须报告输出被截断，非零退出码优先。
func TestRunKeepDescendantsWaitDelay(t *testing.T) {
	for _, code := range []int{0, 17} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			gate, release, err := os.Pipe()
			require.NoError(t, err)
			defer gate.Close()
			defer release.Close()
			cmd := exec.CommandContext(t.Context(), "sh", "-c", `cat <&3 & echo tail; exit "$1"`, "sh", strconv.Itoa(code))
			cmd.ExtraFiles = []*os.File{gate}
			var out bytes.Buffer
			cmd.Stdout = &out
			cmd.WaitDelay = 100 * time.Millisecond
			err = RunKeepDescendants(cmd)
			require.Equal(t, "tail\n", out.String())
			if code == 0 {
				require.ErrorIs(t, err, exec.ErrWaitDelay)
			} else {
				var exit *exec.ExitError
				require.ErrorAs(t, err, &exit)
				require.Equal(t, code, exit.ExitCode())
			}
			require.ErrorIs(t, cmd.Cancel(), os.ErrProcessDone)
		})
	}
}

func TestGroupWaitInterrupted(t *testing.T) {
	cmd, g, grandchild := startHelper(t, "parent")
	interrupted := false
	err := g.wait(cmd, true, func(int) error {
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
