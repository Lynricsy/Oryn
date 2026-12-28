package orbdrt

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// 纵深防御（M11a 审查 S-P1-1）：orbd 自己起的子进程（omp、git、sudo、docker、dockerd、bash 等）
// 一律在「可信 PATH 目录」里解析成绝对路径再执行。可信目录 = orbd 启动时 PATH 中的绝对路径项，
// 去掉 $HOME 之下的（orb 镜像把 ~/.local/bin 放在 PATH 最前，setup 脚本或 agent 往那里放一个同名程序，
// orbd 下次调用时就会执行它）。解析只在 orbd 内部发生；交给子进程的 PATH 不变。

// binResolver 在固定的目录表里查找可执行文件。
type binResolver struct{ dirs []string }

// newBinResolver 由 PATH 值与 $HOME 构造：相对路径项（含空项，即当前目录）与 $HOME 之下的项都被去掉；
// home 为空时只去掉相对路径项。orb 与 runner（M21 起 agent 是下载的 Core，不再需要 ~/.bun/bin）都传真实 $HOME。
func newBinResolver(pathEnv, home string) binResolver {
	if home != "" {
		home = filepath.Clean(home)
	}
	var dirs []string
	seen := map[string]bool{}
	for _, d := range filepath.SplitList(pathEnv) {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		d = filepath.Clean(d)
		if (home != "" && underDir(d, home)) || seen[d] {
			continue
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	return binResolver{dirs: dirs}
}

// underDir 报告 p 是否就是 dir 或位于其下（按路径分量比较；Windows 不区分大小写）。
func underDir(p, dir string) bool {
	if filepath.Dir(dir) == dir { // 根：`/`、`C:\`
		return samePathPrefix(p, dir)
	}
	return (len(p) == len(dir) && samePathPrefix(p, dir)) || samePathPrefix(p, dir+string(filepath.Separator))
}

// look 返回 name 的绝对路径。name 含路径分隔符时原样返回（由配置显式给出，例如 ORYN_AGENT_BIN）。
// Windows 上 name 没有扩展名时按 PATHEXT 依次尝试。
func (b binResolver) look(name string) (string, error) {
	if strings.ContainsRune(name, '/') || strings.ContainsRune(name, filepath.Separator) {
		return name, nil
	}
	names := lookNames(name)
	for _, d := range b.dirs {
		for _, n := range names {
			p := filepath.Join(d, n)
			if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && isExecutable(st) {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("%s: executable not found in trusted PATH directories %v", name, b.dirs)
}

// command 构造执行 name 的命令（不需要取消时传 context.Background()）。解析失败时命令照常返回，
// 但 Start / Run 会报这个错误，绝不回退到进程 PATH 查找。
func (b binResolver) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	path, err := b.look(name)
	if err != nil {
		path = name
	}
	cmd := exec.CommandContext(ctx, path, args...)
	if err != nil {
		cmd.Err = err
	}
	return cmd
}

// groupCommand 同 command，但子进程自成进程组：ctx 取消时 SIGKILL 整组，而不只是组长。git 会把工作交给
// 后代进程（bundle / repack 的 pack-objects 直接拿着输出文件描述符写），只杀 git 本身时后代继续压缩写盘；
// waitDelay 是组长退出后 Wait 等待继承了管道的后代关闭输出的上限，到点强制返回。
// 输出超限等需要提前结束时，调用方用 killCmdGroup 杀整组（组长尚未被 Wait 回收，组号不会被复用）。
func (b binResolver) groupCommand(ctx context.Context, waitDelay time.Duration, name string, args ...string) *exec.Cmd {
	cmd := b.command(ctx, name, args...)
	procgroup.Set(cmd)
	cmd.Cancel = func() error { return procgroup.KillProcess(cmd.Process) }
	cmd.WaitDelay = waitDelay
	return cmd
}

// killCmdGroup SIGKILL groupCommand 启动的整个进程组（未启动时什么也不做）。
func killCmdGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = procgroup.KillProcess(cmd.Process)
	}
}
