//go:build windows

package orbsock

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// RunnerPath 返回 runner 形态的 artifact 控制口（M14）：Windows 上是按 HOME 区分的命名管道
// `\\.\pipe\oryn-runner-<sha256(home) 前 8 位十六进制>`，同一台机器上不同用户的 runner 互不相撞。
func RunnerPath(home string) string {
	sum := sha256.Sum256([]byte(home))
	return `\\.\pipe\oryn-runner-` + hex.EncodeToString(sum[:4])
}

// listen 建命名管道的第一个实例（已有监听者时失败），DACL 只放行当前用户（等价于 unix socket 的 0600）。
func listen(path string) (net.Listener, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("orbsock: current user: %w", err)
	}
	ln, err := winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + u.User.Sid.String() + ")"})
	if err != nil {
		return nil, fmt.Errorf("orbsock: listen %s (already being served?): %w", path, err)
	}
	return ln, nil
}

func dial(ctx context.Context, path string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, path)
}
