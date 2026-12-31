//go:build linux

package orbdrt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

func TestServiceTermDrainsChild(t *testing.T) {
	e := newSvcEnv(t, nil, "")
	e.setup()
	// 组长立即退出，后代需要 300 ms 完成收尾。等 trap 就绪后才请求停止。
	cmd := `exec sh -c 'trap "exit 0" TERM
		(trap "sleep 0.3; echo child-finished; exit 0" TERM; sleep 60 & echo child-ready; wait) &
		wait'`
	e.start(orbsock.ServiceStartParams{Name: "finish", Command: &cmd})
	path := e.rt.svc.logFor("finish").path
	require.Eventually(t, func() bool {
		log, _ := os.ReadFile(path)
		return bytes.Contains(log, []byte("child-ready\n"))
	}, 5*time.Second, 5*time.Millisecond)
	_, err := e.rt.svc.Stop("finish", false)
	require.NoError(t, err)
	log, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(log), "child-finished\n")
}

func TestServiceTermEscalatesAtGrace(t *testing.T) {
	e := newSvcEnv(t, nil, "")
	e.setup()
	// 组长先退，子进程忽略 TERM 并继续占着管道。不能提前杀，也不能等满 2 秒。
	cmd := `exec sh -c 'trap "exit 0" TERM; (trap "" TERM; echo ready; exec sleep 60) & wait'`
	e.start(orbsock.ServiceStartParams{Name: "stubborn", Command: &cmd})
	svc := e.wait("stubborn", runningWithPid)
	path := e.rt.svc.logFor("stubborn").path
	require.Eventually(t, func() bool {
		log, _ := os.ReadFile(path)
		return bytes.Contains(log, []byte("ready\n"))
	}, 5*time.Second, 5*time.Millisecond)
	const grace = 150 * time.Millisecond
	start := time.Now()
	e.rt.svc.StopAll(grace)
	elapsed := time.Since(start)
	require.GreaterOrEqual(t, elapsed, grace)
	require.Less(t, elapsed, time.Second)
	requireGroupDead(t, *svc.Pid, "宽限期过后必须强停仍占着管道的后代")
}

// slowResponse 暂停一次实际的 HTTP 输出，让下一段留在内核管道里。
type slowResponse struct {
	*httptest.ResponseRecorder
	resume chan struct{}
}

func (w *slowResponse) Write(b []byte) (int, error) {
	if bytes.Contains(b, []byte("hold")) {
		<-w.resume
	}
	return w.ResponseRecorder.Write(b)
}

// 额外打开的读端只用于观察，不消费数据。先确认读者取走 hold 且阻塞在写入，
// 再让命令写尾标，等系统关闭最后一个写端之后才放行读者。
func stopWithPendingTail(t *testing.T, dir string, gate *os.File, fd int, stop func()) {
	t.Helper()
	var pid string
	require.Eventually(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "pid"))
		pid = strings.TrimSpace(string(b))
		return pid != ""
	}, 5*time.Second, time.Millisecond)
	pipe, err := os.OpenFile(fmt.Sprintf("/proc/%s/fd/%d", pid, fd), os.O_RDONLY|unix.O_NONBLOCK, 0)
	require.NoError(t, err)
	defer pipe.Close()
	for _, want := range []int{0, len("end-marker\n")} {
		_, err = fmt.Fprintln(gate, "go")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			_, err := os.Stat(filepath.Join(dir, "sent"))
			n, e := unix.IoctlGetInt(int(pipe.Fd()), unix.TIOCINQ)
			return err == nil && e == nil && n == want
		}, time.Second, time.Millisecond)
	}
	if stop != nil {
		stop()
	}
	fds := []unix.PollFd{{Fd: int32(pipe.Fd())}}
	require.Eventually(t, func() bool {
		_, err := unix.Poll(fds, 0)
		return err == nil && fds[0].Revents&unix.POLLHUP != 0
	}, 3*time.Second, 5*time.Millisecond)
}

func tailCommand(t *testing.T, setup string) (string, string, *os.File) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "gate")
	require.NoError(t, mkfifo(t, path, 0o600))
	gate, err := os.OpenFile(path, os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { gate.Close() })
	cmd := `cd ` + shellQuote(dir) + `; exec 3<gate; ` + setup + `; echo $$ >pid
		read -r <&3; echo hold; touch sent; read -r <&3; echo end-marker; exec sleep 60`
	return cmd, dir, gate
}

func TestStopKeepsBufferedOutput(t *testing.T) {
	const setup = `printf '%040960d' 0`
	want := strings.Repeat("0", 40960) + "hold\nend-marker\n"
	t.Run("box-cancel", func(t *testing.T) {
		e := newBoxEnv(t, "")
		cmd, dir, gate := tailCommand(t, setup)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		body, err := json.Marshal(apigen.OrbBoxExecRequest{Command: cmd, Cwd: "~", TimeoutSec: 10})
		require.NoError(t, err)
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/box/exec", bytes.NewReader(body))
		w := &slowResponse{httptest.NewRecorder(), make(chan struct{})}
		done := make(chan struct{})
		go func() { defer close(done); e.rt.handleBoxExec(w, req) }()
		func() {
			defer close(w.resume)
			stopWithPendingTail(t, dir, gate, 1, cancel)
		}()
		<-done
		dec := json.NewDecoder(w.Body)
		var got strings.Builder
		var exit *int
		for dec.More() {
			var line struct {
				D    string
				Exit *int
			}
			require.NoError(t, dec.Decode(&line))
			got.WriteString(line.D)
			exit = line.Exit
		}
		require.NotNil(t, exit)
		require.Equal(t, 137, *exit)
		require.Equal(t, want, got.String())
	})
	t.Run("sandbox-timeout", func(t *testing.T) {
		cp, rt := startSandbox(t)
		cmd, dir, gate := tailCommand(t, setup)
		id, status, b := startJob(t, newOrbHTTP(t, cp, rt), apigen.OrbSandboxExecRequest{Command: cmd, TimeoutSec: 1})
		require.Equal(t, http.StatusOK, status, string(b))
		job, err := rt.sbxJobs.get(id)
		require.NoError(t, err)
		require.Eventually(t, func() bool { n, _ := job.log.stat(); return n == 40960 }, time.Second, time.Millisecond)
		func() {
			job.log.mu.Lock()
			defer job.log.mu.Unlock()
			stopWithPendingTail(t, dir, gate, 1, nil)
		}()
		<-job.done
		require.Equal(t, 124, *job.exit)
		log, err := os.ReadFile(job.logPath)
		require.NoError(t, err)
		require.Equal(t, want, string(log))
	})
	for _, mode := range []string{"agent", "computer"} {
		t.Run(mode, func(t *testing.T) {
			cmd, dir, gate := tailCommand(t, "exec >&2")
			bin := filepath.Join(dir, "tail")
			script := "#!/bin/bash\nif [[ $1 == --version ]]; then echo 1.0.0; exit 0; fi\n" + cmd
			require.NoError(t, os.WriteFile(bin, []byte(script), 0o755))
			rt := startRuntime(t, newFakeCP(t), func(c *Config) { c.AgentBin = bin })
			var kill func()
			var exited <-chan struct{}
			var stderr *lineRing
			if mode == "agent" {
				sup := &supervisor{t: newThread(rt, testThread, rt.home), spec: startSpec{cwd: rt.home, env: os.Environ()}}
				p, err := sup.spawn()
				require.NoError(t, err)
				kill, exited, stderr = p.kill, p.exited, p.stderr
			} else {
				p, err := newComputer(rt).spawn(mainScreen, nil)
				require.NoError(t, err)
				kill, exited, stderr = p.kill, p.exited, p.stderr
			}
			t.Cleanup(func() {
				select {
				case <-exited:
				default:
					kill()
					<-exited
				}
			})
			func() {
				stderr.mu.Lock()
				defer stderr.mu.Unlock()
				stopWithPendingTail(t, dir, gate, 2, kill)
			}()
			<-exited
			require.Equal(t, "hold\nend-marker", stderr.String())
		})
	}
}
