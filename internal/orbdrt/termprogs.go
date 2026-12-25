package orbdrt

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// terminalProgramsMax 是上报的程序名个数上限：只用来告诉主人是什么让 orb 不休眠。
const terminalProgramsMax = 5

// terminalShells 是不算「程序」的 shell，以及只负责承载 shell 的外壳（sudo、tmux 等，里面跑的程序另算）：
// 只是开着终端、停在提示符上的 orb 照常休眠。
var terminalShells = []string{"bash", "zsh", "fish", "sh", "dash", "ksh", "nu", "sudo", "su", "doas", "tmux", "screen"}

// terminalPrograms 返回各线程的终端里正在运行的程序的文件名（去重、排序）；控制面据此不让 orb 休眠。
func (r *Runtime) terminalPrograms(ctx context.Context) []string {
	if !slices.ContainsFunc(r.threadList(), func(t *thread) bool {
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.proc != nil
	}) {
		return nil // 终端由各线程的 omp 打开，没有 omp 就没有终端
	}
	root := filepath.Dir(r.cfg.ProcStat)
	stats, err := readProcStats(ctx, root)
	if err != nil {
		return nil
	}
	return terminalProgramsIn(root, stats, r.procRoots())
}

// terminalProgramsIn 找出 omp 打开的终端（会话首进程是 omp 的后代、带控制终端）和 tmux、screen 窗口里的进程，前台与后台（&）
// 都算；tmux、screen 的服务进程脱离了终端，离开（detach）之后窗口里的程序照样在跑。
// 不算的：shell 本身、按 Ctrl-Z 停住的、已退出的，以及 agent 连到别的主机后停着的 ssh（终端的首进程就是 ssh）。
func terminalProgramsIn(root string, stats map[int]procStat, roots map[int]apigen.OrbProcessOwner) []string {
	var names []string
	for pid, s := range stats {
		if !s.tty || s.state == 'T' || s.state == 'Z' {
			continue
		}
		if procOwner(s.sid, stats, roots, nil).Kind != apigen.OrbProcTerminal &&
			!slices.Contains([]string{"tmux", "screen"}, exeName(root, stats[s.sid].ppid)) {
			continue
		}
		name := exeName(root, pid)
		if name == "" { // 其他用户的进程（sudo、passwd 等）读不到可执行文件
			comm, _ := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "comm"))
			name, _, _ = strings.Cut(strings.TrimSpace(string(comm)), " ")
		}
		if name == "" || slices.Contains(terminalShells, name) || name == "ssh" && pid == s.sid {
			continue
		}
		names = append(names, name)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	return names[:min(len(names), terminalProgramsMax)]
}
