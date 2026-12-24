package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// scene 是真实 omp 用例失败时要留下的现场：agent 起不来、消息一直没有应答时，靠它分清停在哪一段——控制面没写出、omp 没读到、
// 模型端没收到请求，还是在等磁盘或数据库锁。
type scene struct {
	mu   sync.Mutex
	reqs []string
}

// watch 记下模型端收到的每个请求。
func (c *scene) watch(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.reqs = append(c.reqs, fmt.Sprintf("%s %s %d 字节", time.Now().Format("15:04:05.000"), r.URL.Path, r.ContentLength))
		c.mu.Unlock()
		h.ServeHTTP(w, r)
	})
}

// keepScene 让用例失败时在关掉控制面与 agent 之前打印现场；在测试栈建好之后调用。id 返回线程，还没建时为空。
func keepScene(t *testing.T, s *stack, c *scene, id func() string) {
	t.Helper()
	root := filepath.Dir(t.TempDir()) + "/"
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(c.describe(s, id(), root))
		}
	})
}

func (c *scene) describe(s *stack, id, root string) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("现场 %s", time.Now().UTC().Format(time.RFC3339Nano))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if id != "" {
		if row, err := s.srv.Store.Q.GetThread(ctx, id); err == nil {
			line("线程 %s 状态 %s", id, row.State)
		}
		// prompt 在 Core 里另有一道受理闸门：它不应答而 get_state 应答，是卡在受理；两样都不应答，是整条命令队列卡住
		began, ch := time.Now(), make(chan struct{}, 1)
		err := s.srv.Threads.Command(ctx, id, json.RawMessage(`{"type":"get_state"}`), func(json.RawMessage) { ch <- struct{}{} })
		select {
		case <-ch:
			line("get_state %s 后应答 err=%v", time.Since(began).Round(time.Millisecond), err)
		case <-time.After(5 * time.Second):
			line("get_state 5 秒没有应答 err=%v", err)
		}
		rows, err := s.srv.Store.Q.ListOpenThreadSends(ctx, id)
		line("还没结清的消息 %d 条 err=%v", len(rows), err)
		for _, r := range rows {
			line("  %s 状态 %s 停止过 %d 写出于 %v", r.Key, r.State, r.Stopped, r.WrittenAt)
		}
	}
	c.mu.Lock()
	line("模型端收到 %d 个请求，最近的：", len(c.reqs))
	for _, r := range c.reqs[max(0, len(c.reqs)-8):] {
		line("  %s", r)
	}
	c.mu.Unlock()
	began := time.Now()
	f, err := os.CreateTemp(root, "fsync")
	if err == nil {
		_, _ = f.Write(make([]byte, 4096))
		err = f.Sync()
		_ = f.Close()
		_ = os.Remove(f.Name())
	}
	line("同盘写 4 KB 并落盘用了 %s err=%v", time.Since(began).Round(time.Millisecond), err)
	for _, p := range []string{"/proc/loadavg", "/proc/pressure/io"} {
		text, _ := os.ReadFile(p)
		line("%s %s", p, strings.TrimSpace(string(text)))
	}
	inodes := map[string]string{} // 打开着的 .db → 路径，对照 /proc/locks
	for _, pid := range pidsUnder(root) {
		line("%s", procState(pid))
		fds, _ := filepath.Glob(fmt.Sprintf("/proc/%d/fd/*", pid))
		for _, fd := range fds {
			path, _ := os.Readlink(fd)
			if !strings.Contains(path, ".db") {
				continue
			}
			var st syscall.Stat_t
			if syscall.Stat(fd, &st) == nil {
				inodes[fmt.Sprintf(":%d ", st.Ino)] = path
			}
		}
	}
	locks, _ := os.ReadFile("/proc/locks")
	for l := range strings.Lines(string(locks)) {
		for ino, path := range inodes {
			if strings.Contains(l, ino) {
				line("锁 %s ← %s", strings.TrimSpace(l), path)
			}
		}
	}
	return b.String()
}
