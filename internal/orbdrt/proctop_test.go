package orbdrt

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/omprpc"
)

func TestProcTop(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.CopyFS(root, os.DirFS("testdata/proc")))
	const marker = "SYNTHETIC_PRIVATE_ARGUMENT"
	cmd, err := os.ReadFile(filepath.Join(root, "12/cmdline"))
	require.NoError(t, err)
	require.Contains(t, string(cmd), marker)
	// comm 由进程自己改写（Node 的 process.title），也会带出参数；exe 不受进程控制
	stat, err := os.ReadFile(filepath.Join(root, "12/stat"))
	require.NoError(t, err)
	require.Contains(t, string(stat), "(a ) worker)")
	for pid, exe := range map[string]string{
		"12": "/usr/lib/node/bin/node", "20": "/opt/omp (deleted)", "21": "/memfd:" + marker + " (deleted)",
	} {
		require.NoError(t, os.Symlink(exe, filepath.Join(root, pid, "exe")))
	}
	synctest.Test(t, func(t *testing.T) {
		p := &proc{pid: 20, readyCh: make(chan struct{}), cmds: newCmdQueue(), waiters: map[string]chan omprpc.Envelope{}}
		close(p.readyCh)
		r := &Runtime{
			cfg:     Config{ProcStat: filepath.Join(root, "stat")},
			svc:     &serviceSupervisor{svcs: map[string]*svc{"web": {pid: 10}}},
			threads: map[string]*thread{"t1": {id: "t1", proc: p}},
		}
		w := httptest.NewRecorder()
		start := time.Now()
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.localHandler().ServeHTTP(w, httptest.NewRequest("GET", "/proc/top?args=1", nil))
		}()
		synctest.Wait()
		require.Empty(t, w.Body.Bytes())
		require.Len(t, p.cmds.items, 1)
		q, _ := p.cmds.pop()
		h := parseCmdHead(q.line)
		require.Equal(t, "terminal_list", h.Type)
		// 列表中的标题可能含命令行；已退出的终端 PID 也不能用来归因。
		resp, err := omprpc.ParseEnvelope(fmt.Appendf(nil, `{"type":"response","command":"terminal_list","success":true,"id":%q,"data":{"terminals":[
			{"pid":21,"terminalId":"term-12345678-1","kind":"shell","running":true,"title":%q},
			{"pid":23,"terminalId":"term-12345678-2","kind":"background","running":true},
			{"pid":24,"terminalId":"term-12345678-3","kind":"session","running":false}
		]}}`, h.ID, marker))
		require.NoError(t, err)
		p.waiters[h.ID] <- resp
		// PID 12 的用户态 +100、内核态 +25；PID 24 被复用，不可相减。
		for _, pid := range []string{"12", "24"} {
			require.NoError(t, os.Rename(filepath.Join(root, pid, "stat.next"), filepath.Join(root, pid, "stat")))
		}
		<-done
		require.Equal(t, time.Second, time.Since(start))
		require.Equal(t, http.StatusOK, w.Code)
		require.NotContains(t, w.Body.String(), marker)
		require.NotContains(t, w.Body.String(), "worker")
		var top apigen.OrbProcTop
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &top))
		require.Len(t, top.Processes, 10)
		require.Equal(t, apigen.OrbProcess{
			Pid: 12, Name: "node", CPUPct: 125, RssBytes: 3 * int64(os.Getpagesize()),
			Owner: apigen.OrbProcessOwner{Kind: "service", ServiceName: new("web")},
		}, top.Processes[0])
		owners := map[int]apigen.OrbProcessOwner{}
		names := map[int]string{}
		for _, row := range top.Processes[1:] {
			require.Zero(t, row.CPUPct)
			owners[row.Pid] = row.Owner
			names[row.Pid] = row.Name
		}
		require.Equal(t, apigen.OrbProcessOwner{Kind: "agent", ThreadID: new("t1")}, owners[20])
		require.Equal(t, apigen.OrbProcessOwner{Kind: "terminal", ThreadID: new("t1"), TerminalID: new("term-12345678-1")}, owners[22])
		require.Equal(t, apigen.OrbProcessOwner{Kind: "background", ThreadID: new("t1"), TerminalID: new("term-12345678-2")}, owners[23])
		require.Equal(t, apigen.OrbProcessOwner{Kind: "background", ThreadID: new("t1")}, owners[24])
		require.Equal(t, apigen.OrbProcessOwnerKind("other"), owners[30].Kind)
		require.Equal(t, "omp", names[20])
		// 匿名内存文件、没有 exe 可读：不拿 comm 兜底
		require.Empty(t, names[21])
		require.Empty(t, names[22])
		require.Empty(t, p.waiters)
	})
}

func TestProcTopLimitsAndCancellation(t *testing.T) {
	root := t.TempDir()
	for pid := 1; pid <= 52; pid++ {
		dir := filepath.Join(root, strconv.Itoa(pid))
		require.NoError(t, os.Mkdir(dir, 0o755))
		stat := fmt.Sprintf("%d (test) S 0 1 1 0 0 0 0 0 0 0 1 2 0 0 0 0 1 0 1 0 %d", pid, pid)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644))
	}
	synctest.Test(t, func(t *testing.T) {
		r := &Runtime{cfg: Config{ProcStat: filepath.Join(root, "stat")}}
		mux := r.localHandler()
		for _, q := range []string{"limit=0", "limit=-1", "limit=x", "sort=name"} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("GET", "/proc/top?"+q, nil))
			require.Equal(t, 400, w.Code, q)
		}
		for query, want := range map[string]int{"": 10, "limit=2&sort=rss": 2, "limit=51": 50} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest("GET", "/proc/top?"+query, nil))
			var top apigen.OrbProcTop
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &top))
			require.Len(t, top.Processes, want)
			require.Equal(t, 52, top.Processes[0].Pid)
		}
		ctx, cancel := context.WithCancel(t.Context())
		w := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			mux.ServeHTTP(w, httptest.NewRequestWithContext(ctx, "GET", "/proc/top", nil))
		}()
		synctest.Wait()
		start := time.Now()
		cancel()
		<-done
		require.Equal(t, start, time.Now())
		require.Empty(t, w.Body.Bytes())
	})
}
