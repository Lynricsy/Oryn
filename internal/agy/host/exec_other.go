//go:build !linux

package host

import (
	"fmt"
	"io"
)

// ExecMain 在非 Linux 平台上不可用：agy 的隔离依赖 Linux 的降权与 Landlock。
func ExecMain(_ []string, stderr io.Writer) int {
	fmt.Fprintln(stderr, "agy-exec: 只支持 Linux")
	return ExecExitCode
}
