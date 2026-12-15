//go:build unix

package orbsock

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

// RunnerPath 返回 runner 形态的 artifact 控制口路径（M14）：只服务 artifact.call，不与同一 HOME 下 orb 形态的
// orbd.sock 相撞，也不把 thread.* / schedule.* / setup.* 暴露给 runner 上的 agent。
func RunnerPath(home string) string { return filepath.Join(home, ".oryn", "orbd", "runner.sock") }

func listen(path string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(path); err == nil {
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			_ = c.Close()
			return nil, fmt.Errorf("orbsock: %s is already being served", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	return ln, nil
}

func dial(ctx context.Context, path string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", path)
}
