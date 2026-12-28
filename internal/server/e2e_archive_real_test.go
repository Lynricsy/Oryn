package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 归档与休眠不打断还在跑的活，用钉住的真实 omp 核对。没有 omp 时跳过（CI 没有）。

// stepLLM 对正文为 GO 的那条消息逐步作答：每次把上一个工具的结果交给 next，由它给出下一个工具调用；name 为空时结束回合。
type stepLLM struct {
	next func(step int, result string) (name string, args map[string]any)
}

func (l *stepLLM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages []struct {
			Role    string
			Content json.RawMessage
		}
		Tools []json.RawMessage
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	step, result := -1, ""
	for _, m := range body.Messages {
		switch {
		case m.Role == "user" && goRe.Match(m.Content):
			step, result = 0, ""
		case m.Role == "tool" && step >= 0:
			step, result = step+1, string(m.Content)
		}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	chunk := func(delta map[string]any, finish any) {
		b, _ := json.Marshal(map[string]any{"id": "c", "object": "chat.completion.chunk", "created": 0, "model": "m",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		w.(http.Flusher).Flush()
	}
	defer func() { _, _ = io.WriteString(w, "data: [DONE]\n\n") }()
	if step >= 0 && len(body.Tools) > 0 {
		if name, args := l.next(step, result); name != "" {
			b, _ := json.Marshal(args)
			chunk(map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"index": 0, "id": fmt.Sprintf("call_%d", step), "type": "function",
				"function": map[string]any{"name": name, "arguments": string(b)}}}}, nil)
			chunk(map[string]any{}, "tool_calls")
			return
		}
	}
	chunk(map[string]any{"role": "assistant", "content": "done"}, "stop")
}

var goRe = regexp.MustCompile(`\bGO\b`)

// 归档一条还在跑的线程：这一轮里控制面的工具照常可用，名下的沙箱留到这一轮结束，之后才销毁。
func TestE2EArchivedMidTurnRealOmp(t *testing.T) {
	reached, archived := make(chan struct{}), make(chan struct{})
	results := make(chan string, 1)
	hold := make(chan struct{})
	var atFirst, atSecond sync.Once // 同一步可能被多次请求
	r := newRealRig(t, &stepLLM{next: func(step int, result string) (string, map[string]any) {
		switch step {
		case 0:
			atFirst.Do(func() { close(reached) })
			<-archived
			return "bash", map[string]any{"command": "list_artifacts; echo artifacts=$?", "i": "x"}
		case 1:
			atSecond.Do(func() { results <- result })
			<-hold
		}
		return "", nil
	}})
	ctx := context.Background()
	r.create() // 它的环境充当沙箱的机器
	r.idle(r.id)
	box, err := r.srv.Store.Q.GetThread(ctx, r.id)
	require.NoError(t, err)
	r.create()
	r.idle(r.id)
	th, err := r.srv.Store.Q.GetThread(ctx, r.id)
	require.NoError(t, err)
	now := time.Now().UnixMilli()
	sbx := ids.New("sbx")
	_, err = r.srv.Store.DB.Exec(`INSERT INTO sandboxes (id, orb_id, owner_orb_id, owner_thread_id, backend, provider_name, type, created_network, network, state, idle_sec, last_active_at, hard_deadline, created_at, ready_at)
		VALUES (?, ?, ?, ?, 'docker', 'local', 'small', 'none', 'none', 'ready', 1800, ?, ?, ?, ?)`, sbx, *box.OrbID, *th.OrbID, r.id, now, now+int64(time.Hour/time.Millisecond), now, now)
	require.NoError(t, err)
	state := func() string {
		r.srv.Sandboxes.Reconcile(ctx)
		sb, err := r.srv.Store.Q.GetSandbox(ctx, sbx)
		require.NoError(t, err)
		return sb.State
	}

	r.send("prompt", "archive-mid-turn", "GO")
	<-reached
	require.NoError(t, r.srv.Threads.Archive(ctx, r.id))
	close(archived)
	got := <-results
	assert.Contains(t, got, "artifacts=0", "%s", got)
	time.Sleep(time.Second) // 归档后的异步清理有机会动手
	assert.Equal(t, "ready", state(), "这一轮还没结束")

	close(hold)
	r.idle(r.id)
	assert.Contains(t, []string{"destroying", "destroyed"}, state())
}

// agent 用 terminal 工具连到别的主机：那边有命令在跑时环境算有程序在跑，回到提示符之后不算。
func TestE2ERemoteSessionKeepsAwakeRealOmp(t *testing.T) {
	host := sshTarget(t)
	done := filepath.Join(t.TempDir(), "done")
	termRe := regexp.MustCompile(`term-[0-9a-zA-Z-]+`)
	r := newRealRig(t, &stepLLM{next: func(step int, result string) (string, map[string]any) {
		switch step {
		case 0:
			return "terminal", map[string]any{"action": "open", "host": host, "i": "x"}
		case 1:
			t.Log("open:", result)
			return "terminal", map[string]any{"action": "exec", "id": termRe.FindString(result), "wait": 1, "i": "x",
				"command": "while [ ! -f '" + done + "' ]; do sleep 0.2; done"}
		case 2:
			t.Log("exec:", result)
		}
		return "", nil
	}})
	r.create()
	r.idle(r.id)
	r.send("prompt", "remote-session", "GO")
	th, err := r.srv.Store.Q.GetThread(context.Background(), r.id)
	require.NoError(t, err)
	programs := func() []string { return r.srv.Orbs.Terminals(*th.OrbID) }
	require.Eventually(t, func() bool { return len(programs()) > 0 }, 60*time.Second, 100*time.Millisecond, "远程命令在跑")
	assert.Equal(t, []string{"ssh"}, programs())
	r.idle(r.id)
	time.Sleep(20 * time.Second) // 回合早已结束，再等一次采样
	assert.Equal(t, []string{"ssh"}, programs(), "回合结束后命令还在跑")
	row, err := r.srv.Store.Q.GetThread(context.Background(), r.id)
	require.NoError(t, err)
	assert.Equal(t, threads.StateIdle, row.State)

	require.NoError(t, os.WriteFile(done, nil, 0o600))
	require.Eventually(t, func() bool { return len(programs()) == 0 }, 60*time.Second, 100*time.Millisecond, "停在提示符上的会话不算")
}

// sshTarget 起一个只认测试密钥的 sshd，让 PATH 里的 ssh 用这把密钥，返回连接目标。
func sshTarget(t *testing.T) string {
	t.Helper()
	sshd, err := exec.LookPath("sshd")
	if err != nil {
		t.Skip("没有 sshd")
	}
	ssh, err := exec.LookPath("ssh")
	require.NoError(t, err)
	dir := t.TempDir()
	for _, k := range []string{"host", "id"} {
		out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, k)).CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := l.Addr().(*net.TCPAddr).Port
	require.NoError(t, l.Close())
	cmd := exec.Command(sshd, "-D", "-e", "-f", "/dev/null", "-h", filepath.Join(dir, "host"), "-p", fmt.Sprint(port), "-o", "ListenAddress=127.0.0.1",
		"-o", "AuthorizedKeysFile="+filepath.Join(dir, "id.pub"), "-o", "StrictModes=no", "-o", "PidFile=none")
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	bin := filepath.Join(dir, "bin")
	require.NoError(t, os.Mkdir(bin, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nexec '"+ssh+"' -F /dev/null -i '"+filepath.Join(dir, "id")+
		"' -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \"$@\"\n"), 0o755))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	me, err := user.Current()
	require.NoError(t, err)
	return fmt.Sprintf("%s@127.0.0.1:%d", me.Username, port)
}
