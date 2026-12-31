package orbdrt

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// 已取得浏览器引用的停止请求，可能到主进程被回收后才发信号。
// 让旧记录里的数字指向测试自己的 cat 组，模拟 PID 被复用。
func TestDesktopLateBrowserSignal(t *testing.T) {
	e := newDeskEnv(t, nil)
	e.wait("display ready", displayIs(true))
	o := newOrbHTTP(t, e.cp, e.rt)
	resp, _ := o.do(http.MethodDelete, "/desktop/profile", nil, nil, nil)
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
	d := e.rt.desk
	require.NoError(t, d.startBrowser(t.Context()))
	d.mu.Lock()
	old := *d.proc
	d.mu.Unlock()
	port := d.devtoolsPort()
	d.killBrowser()
	require.Equal(t, apigen.OrbBrowserStatusStopped, d.snapshot().Browser)
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	require.NoError(t, err)
	require.NoError(t, ln.Close())
	resp, _ = e.cdpGet("/json/version")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Positive(t, d.browserPid())
	for _, action := range []string{"close", "exit"} {
		t.Run(action, func(t *testing.T) {
			cmd := exec.Command("cat")
			in, err := cmd.StdinPipe()
			require.NoError(t, err)
			procgroup.Set(cmd)
			require.NoError(t, cmd.Start())
			old.pid = cmd.Process.Pid
			old.exited = make(chan struct{})
			if action == "close" {
				d.requestClose(t.Context(), &old, "")
			} else {
				d.onBrowserExit(&old)
			}
			_ = in.Close()
			require.NoError(t, cmd.Wait(), "旧浏览器不应向占用该号码的新进程发信号")
		})
	}
}

// 中继组长收到 TERM 后退出，后代忽略 TERM 且没有继承输出，不能靠等待 EOF 代替清组。
func TestBrowserRelayStopReapsDescendants(t *testing.T) {
	dir := t.TempDir()
	gate := filepath.Join(dir, "gate")
	require.NoError(t, syscall.Mkfifo(gate, 0o600))
	fd, err := os.OpenFile(gate, os.O_RDWR, 0)
	require.NoError(t, err)
	defer fd.Close()
	bin := filepath.Join(dir, "relay")
	require.NoError(t, os.WriteFile(bin, []byte(`#!/bin/sh
trap 'exit 0' TERM
echo $$ >pid
(trap '' TERM; echo 'browser relay listening'; exec cat <gate >/dev/null 2>&1) &
wait
`), 0o755))
	r := &Runtime{home: dir, cfg: Config{AgentBin: bin}}
	f := &threadRelayFront{mgr: newBrowserRelayManager(r)}
	stop, err := f.startOmpBrowserRelay(t.Context(), 1234, "test")
	require.NoError(t, err)
	start := time.Now()
	stop()
	require.Less(t, time.Since(start), browserRelayStopGrace)
	b, err := os.ReadFile(filepath.Join(dir, "pid"))
	require.NoError(t, err)
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	require.NoError(t, err)
	requireGroupDead(t, pid, "停止中继不能留下孤儿进程")
}
