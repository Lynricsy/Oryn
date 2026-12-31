//go:build !linux

package render

import (
	"fmt"
	"io"
)

// ExecMain 在非 Linux 平台上不可用：渲染依赖 Linux 的降权与 Landlock。
func ExecMain(_ []string, stderr io.Writer) int {
	fmt.Fprintln(stderr, "render-exec: 只支持 Linux")
	return ExecExitCode
}
