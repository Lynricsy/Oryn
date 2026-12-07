//go:build linux

package host

import (
	"fmt"
	"io"
	"os"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/Lynricsy/Oryn/internal/sandbox"
)

// agyFsizeLimit 是 agy 进程树单个文件的大小上限（会话库与日志不该超过它）。
const agyFsizeLimit = 1 << 30

// ExecMain 是 `orynd agy-exec` 的实现，返回进程退出码（成功时不返回：进程被 agy 替换）。
// 顺序：降权（仅 root）→ RLIMIT_FSIZE → 重设 PDEATHSIG → no_new_privs → Landlock 文件白名单 → Landlock 只放行连出口代理
// 的端口 → execve。不是 root（没换账号）时文件白名单必须生效，否则拒绝执行。任何一步失败都以 ExecExitCode 退出并在
// stderr 写一行原因。
func ExecMain(args []string, stderr io.Writer) int {
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "agy-exec: "+format+"\n", a...)
		return ExecExitCode
	}
	a, err := ParseExecArgs(args)
	if err != nil {
		return fail("%v", err)
	}
	switch euid := os.Geteuid(); {
	case euid == 0 && a.UID < 0:
		return fail("以 root 运行时必须给出降权的 uid")
	case euid != 0 && a.UID >= 0 && a.UID != euid:
		return fail("以 uid %d 运行，不能切换到 uid %d", euid, a.UID)
	case euid != 0:
		a.UID, a.GID = -1, -1
	}
	if err := sandbox.DropPrivileges(a.UID, a.GID); err != nil {
		return fail("降权失败：%v", err)
	}
	if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &unix.Rlimit{Cur: agyFsizeLimit, Max: agyFsizeLimit}); err != nil {
		return fail("RLIMIT_FSIZE：%v", err)
	}
	// 换 uid 会清掉父进程设的 PR_SET_PDEATHSIG，重新设上；设之前父进程已经退出就不再继续
	if err := unix.Prctl(unix.PR_SET_PDEATHSIG, uintptr(syscall.SIGKILL), 0, 0, 0); err != nil {
		return fail("PR_SET_PDEATHSIG：%v", err)
	}
	if os.Getppid() == 1 {
		return fail("orynd 已退出")
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fail("PR_SET_NO_NEW_PRIVS：%v", err)
	}
	// agy 放在降权账号进不去的位置时 execve 只会报含糊的 EACCES，这里先查
	if err := unix.Access(a.Argv[0], unix.X_OK); err != nil {
		return fail("agy 账号（uid %d）不能执行 %s：%v。把 antigravity.agy_path 设到该账号能进入的位置", os.Getuid(), a.Argv[0], err)
	}
	applied, err := sandbox.RestrictPaths(a.ReadWrite, a.ReadOnly, a.Exec)
	if err != nil {
		return fail("Landlock 文件规则：%v", err)
	}
	if !applied && a.UID < 0 {
		return fail("没换账号而 Landlock 不可用：限不住 agy 的文件访问，拒绝执行")
	}
	if _, err := sandbox.RestrictConnect(a.Port); err != nil {
		return fail("Landlock 网络规则：%v", err)
	}
	err = syscall.Exec(a.Argv[0], a.Argv, os.Environ())
	return fail("执行 %s：%v", a.Argv[0], err)
}
