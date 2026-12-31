package orbdrt

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 组长先退，后代仍在写 stderr。若先 Wait 回收，取消要么失效，要么可能打到复用的组号。
func TestCancelDuringCommandDrain(t *testing.T) {
	for _, mode := range []string{"git", "sync", "archive", "design", "prepare", "setup"} {
		t.Run(mode, func(t *testing.T) {
			const script = `echo $$ >leader
(exec 3<gate; echo ready >ready; exec cat <&3 >&2) &
echo $! >child`
			r, dir := fakeGitRuntime(t, `cd "$2"; `+script)
			gate := filepath.Join(dir, "gate")
			require.NoError(t, syscall.Mkfifo(gate, 0600))
			fd, err := os.OpenFile(gate, os.O_RDWR, 0)
			require.NoError(t, err)
			defer fd.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				var err error
				switch mode {
				case "git":
					_, err = r.git(ctx, dir, nil, 100, "status")
				case "sync":
					_, err = r.gitLong(ctx, dir, nil, nil, "status")
				case "archive":
					_, err = r.wsGitRun(ctx, dir, nil, io.Discard, "status")
				case "design":
					_, err = r.designExec(ctx, dir, nil, nil, "/bin/sh", "-c", script)
				case "prepare":
					p := prepareRun{ctx: ctx, req: PrepareRequest{Dir: dir}}
					_, err = p.shell(script, time.Minute)
				case "setup":
					l := setupLogger{r: r, file: io.Discard}
					err = l.run(ctx, "", dir, nil, "/bin/sh", "-c", script)
				}
				done <- err
			}()
			leader := readPid(t, filepath.Join(dir, "leader"))
			child := readPid(t, filepath.Join(dir, "child"))
			require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(dir, "ready")); return err == nil && procGone(leader) }, time.Second, time.Millisecond)
			if _, err = os.Stat(fmt.Sprintf("/proc/%d", leader)); err != nil {
				t.Errorf("排空期间提前释放了组长 PID：%v", err)
			}
			cancel()
			select {
			case err = <-done:
				require.Error(t, err)
			case <-time.After(time.Second):
				fd.Close()
				<-done
				t.Fatal("取消未能中断后代")
			}
			require.Eventually(t, func() bool { return procGone(child) }, time.Second, time.Millisecond)
		})
	}
}
