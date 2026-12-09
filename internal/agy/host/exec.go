package host

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/sandbox"
)

// ExecCommand 是 orynd 里 agy-exec 子命令的名字（`orynd agy-exec …`）。
const ExecCommand = "agy-exec"

// ExecExitCode 是 agy-exec 在执行 agy 之前任何一步失败时的退出码（stderr 另有一行原因）。
const ExecExitCode = 70

// ExecArgs 是 `orynd agy-exec --uid <n> --gid <n> --port <n> [--rw P]… [--ro P]… [--exec P]… -- <argv…>` 的参数。
type ExecArgs struct {
	// UID / GID 是降权目标；UID < 0 表示不换账号（orynd 不是 root）。
	UID, GID int
	// Port 是 agy 唯一允许 connect 的 TCP 端口（出口代理）。
	Port uint16
	// ReadWrite / ReadOnly / Exec 是 Landlock 文件规则（见 sandbox.RestrictPaths）。
	ReadWrite, ReadOnly, Exec []string
	// Argv 是要执行的程序（argv[0] 是绝对路径）与它的参数。
	Argv []string
}

// Args 返回 orynd 的命令行参数（不含 orynd 自己的 argv[0]）。
func (a ExecArgs) Args() []string {
	out := []string{ExecCommand, "--uid", strconv.Itoa(a.UID), "--gid", strconv.Itoa(a.GID), "--port", strconv.Itoa(int(a.Port))}
	for _, g := range []struct {
		flag  string
		paths []string
	}{{"--rw", a.ReadWrite}, {"--ro", a.ReadOnly}, {"--exec", a.Exec}} {
		for _, p := range g.paths {
			out = append(out, g.flag, p)
		}
	}
	out = append(out, "--")
	return append(out, a.Argv...)
}

// pathList 是可重复的路径 flag。
type pathList []string

func (l *pathList) String() string { return strings.Join(*l, ",") }

func (l *pathList) Set(v string) error {
	if !filepath.IsAbs(v) {
		return fmt.Errorf("路径 %q 必须是绝对路径", v)
	}
	*l = append(*l, v)
	return nil
}

// ParseExecArgs 解析 agy-exec 之后的参数：uid 为 -1（不换账号）或非 root 的 uid，三个数值参数都必须给，
// 路径都是绝对路径，`--` 之后的 argv[0] 是绝对路径。
func ParseExecArgs(args []string) (ExecArgs, error) {
	fs := flag.NewFlagSet(ExecCommand, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	uid := fs.Int("uid", -2, "")
	gid := fs.Int("gid", -2, "")
	port := fs.Int("port", 0, "")
	var rw, ro, ex pathList
	fs.Var(&rw, "rw", "")
	fs.Var(&ro, "ro", "")
	fs.Var(&ex, "exec", "")
	if err := fs.Parse(args); err != nil {
		return ExecArgs{}, err
	}
	switch {
	case *uid == 0 || *uid < -1:
		return ExecArgs{}, errors.New("--uid 必须是 -1（不换账号）或非 root 的 uid")
	case *uid > 0 && *gid < 0, *uid == -1 && *gid != -1:
		return ExecArgs{}, errors.New("--gid 必须与 --uid 一起给出（不换账号时为 -1）")
	case *port < 1 || *port > 65535:
		return ExecArgs{}, errors.New("--port 必须在 1–65535 之间")
	}
	if n := len(args) - fs.NArg(); n == 0 || args[n-1] != "--" {
		return ExecArgs{}, errors.New("要执行的程序必须放在 -- 之后")
	}
	argv := fs.Args()
	if len(argv) == 0 || !filepath.IsAbs(argv[0]) {
		return ExecArgs{}, errors.New("-- 之后的程序必须是绝对路径")
	}
	return ExecArgs{UID: *uid, GID: *gid, Port: uint16(*port), ReadWrite: rw, ReadOnly: ro, Exec: ex, Argv: argv}, nil
}

// systemReadOnly 是 agy 只读的系统路径（不存在的由 RestrictPaths 跳过）：TLS 根证书（/etc/ssl/certs 下多是指向
// /etc/ca-certificates 或 /etc/pki 的符号链接，Landlock 按真实位置判断，目标目录也要放）、名字解析与账号表、时区、
// 动态链接的共享库，以及随机数设备。/proc 整个只读：agy 的 worker 是子进程，/proc/self 会解析到 agy-exec 自己的 pid；
// 别的进程的敏感文件（environ、mem 等）受 ptrace 检查保护，Landlock 不允许域内进程 ptrace 域外进程。
var systemReadOnly = []string{
	"/etc/ssl", "/etc/ca-certificates", "/etc/pki", "/usr/share/ca-certificates",
	"/etc/resolv.conf", "/etc/hosts", "/etc/nsswitch.conf", "/etc/passwd", "/etc/group", "/etc/localtime",
	"/usr/share/zoneinfo", "/etc/ld.so.cache", "/usr/lib", "/usr/lib64", "/lib", "/lib64",
	"/proc", "/dev/urandom", "/dev/random", "/dev/zero",
}

// execArgs 组出在账号 a 下以沙箱运行 bin 的 agy-exec 参数。
func (h *Host) execArgs(a account, bin string, args []string) (ExecArgs, error) {
	real, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return ExecArgs{}, fmt.Errorf("antigravity: %w", err)
	}
	if real, err = filepath.Abs(real); err != nil {
		return ExecArgs{}, fmt.Errorf("antigravity: %w", err)
	}
	// agy 可能拉起同目录下的辅助程序（worker、language server），整个目录可执行
	execs := []string{filepath.Dir(real)}
	if paths, err := sandbox.ExecPaths(real); err == nil {
		execs = append(execs, paths...)
	}
	return ExecArgs{
		UID: a.uid, GID: a.gid, Port: h.proxy.Port(),
		ReadWrite: []string{h.GeminiDir(), h.workRoot(), h.logDir(), "/dev/null"},
		ReadOnly:  systemReadOnly,
		Exec:      execs,
		Argv:      append([]string{bin}, args...),
	}, nil
}

// env 从零构造 agy 的环境变量（计划第 1 节）：出口只有本机代理；凭据强制落文件（三种已知写法一起给）；不自动更新。
func (h *Host) env() []string {
	proxy := "http://" + h.proxy.Addr()
	return []string{
		"PATH=/usr/bin:/bin",
		"LANG=C.UTF-8",
		"HOME=" + h.homeDir(),
		"TMPDIR=" + h.tmpDir(),
		"HTTPS_PROXY=" + proxy, "https_proxy=" + proxy,
		"HTTP_PROXY=" + proxy, "http_proxy=" + proxy,
		"NO_PROXY=127.0.0.1", "no_proxy=127.0.0.1",
		"AGY_CLI_DISABLE_AUTO_UPDATE=1",
		"SSH_TTY=oryn",
		"AGY_ACP_FORCE_FILE_STORAGE=1",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=/nonexistent",
	}
}

// command 组出运行 `bin args…` 的命令：预置目录，按本机能力经 agy-exec 降权与施加沙箱（SkipSandbox 时直接执行），
// 环境从零构造，cwd 是 <dir>/work，独立进程组（ctx 取消时整组 SIGKILL）。调用方用 childproc.Start 启动。
func (h *Host) command(ctx context.Context, bin string, args ...string) (*exec.Cmd, error) {
	a, err := h.account()
	if err != nil {
		return nil, err
	}
	if err := h.prepare(a); err != nil {
		return nil, err
	}
	var cmd *exec.Cmd
	if h.opts.SkipSandbox {
		cmd = exec.CommandContext(ctx, bin, args...)
	} else {
		if _, err := h.check(); err != nil {
			return nil, err
		}
		ea, err := h.execArgs(a, bin, args)
		if err != nil {
			return nil, err
		}
		cmd = exec.CommandContext(ctx, h.exe, ea.Args()...)
	}
	cmd.Env = h.env()
	cmd.Dir = h.workRoot()
	setProcGroup(cmd)
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	cmd.WaitDelay = 5 * time.Second
	return cmd, nil
}

// Check 报告本机对 agy 的隔离能力（设置页如实显示）。
func (h *Host) Check() agyapi.Sandbox {
	s, _ := h.check()
	return s
}

// Usable 在本机不能隔离地运行 agy 时返回原因：非 Linux；root 下建不出或解析不了专用账号；
// 不是 root（换不了账号）而 Landlock 又不可用、限不住文件访问。
func (h *Host) Usable() error {
	_, err := h.check()
	return err
}

// check 是 Check 与 Usable 的实现。
func (h *Host) check() (agyapi.Sandbox, error) {
	var s agyapi.Sandbox
	if runtime.GOOS != "linux" {
		s.Notes = []string{"agy 网关只支持 Linux 控制面"}
		return s, agyapi.Errorf(409, "antigravity_unavailable", "agy 网关只支持 Linux 控制面")
	}
	abi, perr := sandbox.Probe()
	s.LandlockABI = abi
	s.RestrictPaths = perr == nil && abi >= 1
	s.RestrictConnect = perr == nil && abi >= 4
	switch {
	case perr != nil:
		s.Notes = append(s.Notes, fmt.Sprintf("Landlock 不可用（%v）：限不住 agy 的文件访问与出站连接", perr))
	case abi < 4:
		s.Notes = append(s.Notes, fmt.Sprintf("内核的 Landlock ABI 是 %d，管不到 TCP：agy 只经 HTTPS_PROXY 约定走出口代理，不是强制", abi))
	}
	if os.Geteuid() == 0 {
		a, err := h.account()
		if err != nil {
			s.Notes = append(s.Notes, err.Error())
			return s, agyapi.Errorf(409, "antigravity_unavailable", "%v", err)
		}
		s.SwitchUser, s.User = true, a.name
		if err := parentsReachable(h.Dir(), a.name); err != nil {
			s.Notes = append(s.Notes, err.Error())
			return s, agyapi.Errorf(409, "antigravity_unavailable", "%v", err)
		}
		return s, nil
	}
	s.Notes = append(s.Notes, "orynd 不是 root：agy 与 orynd 同账号运行，文件隔离只靠 Landlock")
	if !s.RestrictPaths {
		return s, agyapi.Errorf(409, "antigravity_unavailable", "orynd 不是 root（换不了账号），Landlock 又不可用：限不住 agy 的文件访问，拒绝启用。以 root 运行 orynd，或换支持 Landlock 的内核")
	}
	return s, nil
}

// parentsReachable 检查 dir 的每一级父目录对其他用户可进入（other 的 x 位）：dir 本身归专用账号，但 0700 的
// data_dir 之类的父目录会让它连自己的目录都进不去（同协调宿主 coordinator.dir 的限制）。
func parentsReachable(dir, who string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	for p := filepath.Dir(abs); ; p = filepath.Dir(p) {
		if st, err := os.Stat(p); err == nil && st.Mode().Perm()&0o001 == 0 {
			return fmt.Errorf("专用账号 %s 进不去 %s（%s 的权限是 %v）：把 antigravity.dir 设到私有目录之外", who, abs, p, st.Mode().Perm())
		}
		if p == "/" || p == filepath.Dir(p) {
			return nil
		}
	}
}
