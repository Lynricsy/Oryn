package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 命令里改的文件也认得出是 agent 改的，回合正常结束、模型额度用完中断、主人停止都一样；同一轮里别人直接改磁盘的认不成 agent 的。
func TestE2ETurnByAgentRealOmp(t *testing.T) {
	// Core 不记系统临时目录里的改动，线程的家目录要放到外面。命令启动的程序写了什么靠 seccomp 监听，在 omp 自己的命令里跑这个用例时监听不上，所以只用重定向
	tmp := os.TempDir()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	t.Setenv("TMPDIR", home)
	t.TempDir()
	t.Setenv("TMPDIR", tmp)
	llm := &doLLM{}
	var broke atomic.Bool // 工具跑完、再问模型时答 402
	r := newRealRig(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		var body struct{ Messages []struct{ Role string } }
		_ = json.Unmarshal(raw, &body)
		if n := len(body.Messages); broke.Load() && n > 0 && body.Messages[n-1].Role == "tool" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = io.WriteString(w, `{"error":{"message":"insufficient quota","code":"insufficient_quota"}}`)
			return
		}
		req.Body = io.NopCloser(bytes.NewReader(raw))
		llm.ServeHTTP(w, req)
	}))
	r.create()
	orb := r.idle(r.id).OrbID
	dir := filepath.Join(r.drv.HomeDir(orb), "workspace")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	write := func(p, text string) { require.NoError(t, os.WriteFile(filepath.Join(dir, p), []byte(text), 0o644)) }
	for _, p := range []string{"a.txt", "b.txt", "c.txt", "d.txt", "e.txt"} {
		write(p, "1\n")
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "."}, {"-c", "user.name=T", "-c", "user.email=t@example.com", "commit", "-qm", "base"}} {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	changed := func(p string) {
		t.Helper()
		require.Eventually(t, func() bool { b, _ := os.ReadFile(filepath.Join(dir, p)); return string(b) == "1\n2\n" }, time.Minute, 10*time.Millisecond, p)
	}
	send := func(cmd map[string]string) {
		t.Helper()
		frame, _ := json.Marshal(cmd)
		require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, frame, func(json.RawMessage) {}))
	}
	api := func(path, query string) string {
		return "/api/v1/orbs/" + orb + "/git/" + path + "?thread=" + r.id + query
	}
	// byAgent 是带着 text 的那一轮改动的文件 → 是不是记着 agent 写过；回看与撤回清单要说得一样。
	byAgent := func(text string) map[string]bool {
		t.Helper()
		var turn string
		require.Eventually(t, func() bool {
			rows, err := r.srv.Store.Q.ListEntriesAfter(context.Background(), db.ListEntriesAfterParams{ThreadID: r.id, Limit: 1000})
			require.NoError(t, err)
			for _, e := range rows {
				if strings.Contains(string(e.Payload), `"role":"user"`) && strings.Contains(string(e.Payload), text) {
					turn = e.EntryID
				}
			}
			return turn != ""
		}, time.Minute, 20*time.Millisecond)
		got := map[string]bool{}
		require.Eventually(t, func() bool {
			var d apigen.GitSnapshotDiff
			r.rest("GET", api("snapshot-diff", "&turn="+turn), nil, &d, 200)
			if !d.Available {
				return false
			}
			for _, f := range *d.Files {
				got[f.Path] = false
			}
			for _, p := range d.ByAgent {
				got[p] = true
			}
			return true
		}, time.Minute, 20*time.Millisecond)
		r.waitThread(r.id, time.Minute, func(v threadView) bool { return v.State != "working" })
		var p apigen.TurnUndoPreview
		r.rest("POST", api("turn-undo/preview", ""), apigen.TurnUndoPreviewRequest{Turns: []string{turn}}, &p, 200)
		undo := map[string]bool{}
		for _, it := range p.Repos[0].Items {
			undo[it.File.Path] = it.ByAgent
		}
		assert.Equal(t, got, undo)
		return got
	}

	r.prompt(r.id, "正常结束 DO(echo 2 >> a.txt)")
	assert.Equal(t, map[string]bool{"a.txt": true}, byAgent("正常结束"))

	broke.Store(true)
	send(map[string]string{"type": "prompt", "message": "额度用完 DO(echo 2 >> b.txt)"})
	changed("b.txt")
	assert.Equal(t, map[string]bool{"b.txt": true}, byAgent("额度用完"))
	broke.Store(false)

	send(map[string]string{"type": "prompt", "message": "主人停止 DO(echo 2 >> c.txt; sleep 60)"})
	changed("c.txt")
	turn, err := r.srv.Threads.RunningTurn(context.Background(), r.id)
	require.NoError(t, err)
	require.NotNil(t, turn)
	send(map[string]string{"type": "abort", "orynTurn": turn.ID})
	assert.Equal(t, map[string]bool{"c.txt": true}, byAgent("主人停止"))

	send(map[string]string{"type": "prompt", "message": "别人也改 DO(echo 2 >> d.txt; until [ -e .git/go ]; do sleep 0.05; done)"})
	changed("d.txt")
	write("e.txt", "别人改的\n")
	write(".git/go", "")
	assert.Equal(t, map[string]bool{"d.txt": true, "e.txt": false}, byAgent("别人也改"))
}
