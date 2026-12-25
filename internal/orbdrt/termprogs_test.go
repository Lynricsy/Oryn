package orbdrt

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 终端里有程序在跑才不休眠：前台、后台和别的用户的都算；只停在提示符上、按 Ctrl-Z 停住、已退出的不算，不是从终端里起的也不算。
func TestTerminalPrograms(t *testing.T) {
	type p struct {
		pid, ppid, sid int
		state, tty     string
		exe            string // 空 = 读不到
	}
	const omp = 100
	shell := p{200, omp, 200, "S", "34816", "/usr/bin/bash"}
	for name, c := range map[string]struct {
		procs []p
		want  []string
	}{
		"只开着终端":       {[]p{shell}, nil},
		"前台程序":        {[]p{shell, {201, 200, 200, "S", "34816", "/usr/bin/make"}, {202, 201, 200, "R", "34816", "/usr/bin/cc"}}, []string{"cc", "make"}},
		"脚本与后台任务":     {[]p{shell, {201, 200, 200, "S", "34816", "/usr/bin/bash"}, {202, 201, 200, "S", "34816", "/usr/bin/sleep"}}, []string{"sleep"}},
		"直接运行的命令":     {[]p{{300, omp, 300, "S", "34817", "/usr/bin/node"}}, []string{"node"}},
		"sudo 的程序":    {[]p{shell, {201, 200, 200, "S", "34816", ""}}, []string{"proc-201"}},
		"sudo 里的提示符":  {[]p{shell, {201, 200, 200, "S", "34816", "/usr/bin/sudo"}, {202, 201, 202, "S", "34817", "/usr/bin/bash"}}, nil},
		"tmux 里的程序":   {[]p{{600, 1, 600, "S", "0", "/usr/bin/tmux"}, {601, 600, 601, "S", "34819", "/usr/bin/bash"}, {602, 601, 601, "R", "34819", "/usr/bin/make"}}, []string{"make"}},
		"只连着空的 tmux":  {[]p{shell, {201, 200, 200, "S", "34816", "/usr/bin/tmux"}, {600, 1, 600, "S", "0", "/usr/bin/tmux"}, {601, 600, 601, "S", "34819", "/usr/bin/bash"}}, nil},
		"停住的与已退出的":    {[]p{shell, {201, 200, 200, "T", "34816", "/usr/bin/vim"}, {202, 200, 200, "Z", "34816", ""}}, nil},
		"agent 的远程会话": {[]p{{300, omp, 300, "S", "34817", "/usr/bin/ssh"}}, nil},
		"自己敲的 ssh":    {[]p{shell, {201, 200, 200, "S", "34816", "/usr/bin/ssh"}}, []string{"ssh"}},
		"没有终端的后台命令":   {[]p{{400, omp, 400, "R", "0", "/usr/bin/node"}}, nil},
		"不是 omp 开的":   {[]p{{500, 1, 500, "S", "34818", "/usr/bin/bash"}, {501, 500, 500, "R", "34818", "/usr/bin/make"}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			for _, q := range append(c.procs, p{omp, 1, omp, "S", "0", "/usr/local/bin/omp"}) {
				dir := filepath.Join(root, strconv.Itoa(q.pid))
				require.NoError(t, os.Mkdir(dir, 0o755))
				stat := fmt.Sprintf("%d (a b) %s %d %d %d %s 0 0 0 0 0 0 1 1 0 0 0 0 0 0 %d 0 1 0", q.pid, q.state, q.ppid, q.pid, q.sid, q.tty, q.pid)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "comm"), fmt.Appendf(nil, "proc-%d --secret\n", q.pid), 0o644))
				if q.exe != "" {
					require.NoError(t, os.Symlink(q.exe, filepath.Join(dir, "exe")))
				}
			}
			stats, err := readProcStats(t.Context(), root)
			require.NoError(t, err)
			thread := "t1"
			got := terminalProgramsIn(root, stats, map[int]apigen.OrbProcessOwner{omp: {Kind: apigen.OrbProcAgent, ThreadID: &thread}})
			assert.ElementsMatch(t, c.want, got)
		})
	}
}
