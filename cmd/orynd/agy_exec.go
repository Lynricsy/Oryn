package main

import (
	"os"

	"github.com/Lynricsy/Oryn/internal/agy/host"
)

// agyExec 是 `orynd agy-exec --uid <n> --gid <n> --port <n> [--rw P]… [--ro P]… [--exec P]… -- <agy 参数…>` 的入口
// （M50）：由 orynd 自己拉起，降权、设 rlimit 与 no_new_privs、用 Landlock 限住文件访问并只放行连出口代理的端口，
// 然后执行 agy。不读配置文件；失败时以 70 退出并在 stderr 写一行原因。
func agyExec(args []string) int {
	return host.ExecMain(args, os.Stderr)
}
