package orbdrt

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// agentWrote 是这几轮里 agent（含子 agent）自己写过的文件：轮次 → 仓库内相对路径。取自 Core 写在会话目录里的改动日志：
// 编辑工具之外，命令和它启动的程序写了什么也都有。二进制、很大的文件与被忽略的文件不记，有的环境里监听不上命令，
// 所以没有记录不等于不是 agent 改的。读不到时为空。一个线程的日志不管几轮只读一遍。
func (r *Runtime) agentWrote(top string, turns ...*snapshotTurn) map[string]map[string]bool {
	wrote := map[string]map[string]bool{}
	byThread := map[string][]*snapshotTurn{}
	for _, s := range turns {
		// 记录来自仓库，不可信：线程号要当路径的一段用
		if s != nil && validSnapshotTurn(s.Thread) && s.Started != 0 && s.Ended != 0 {
			byThread[s.Thread] = append(byThread[s.Thread], s)
			wrote[s.Turn] = map[string]bool{}
		}
	}
	for thread, turns := range byThread {
		dir := filepath.Join(r.home, ".oryn", "threads", thread)
		sessions, _ := os.ReadDir(dir)
		for _, d := range sessions {
			if !d.IsDir() {
				continue
			}
			readJournal(filepath.Join(dir, d.Name(), commitJournal), func(at int64, path string) {
				rel, err := filepath.Rel(top, path)
				if err != nil || !filepath.IsLocal(rel) {
					return
				}
				for _, s := range turns {
					if at >= s.Started/1e6 && at <= s.Ended/1e6 {
						wrote[s.Turn][filepath.ToSlash(rel)] = true
					}
				}
			})
		}
	}
	return wrote
}

func readJournal(file string, each func(at int64, path string)) {
	f, err := os.Open(file)
	if err != nil {
		return
	}
	defer f.Close()
	in := bufio.NewReader(f)
	for {
		line, err := in.ReadBytes('\n')
		if err != nil { // 最后没写完的一行不要
			return
		}
		var c struct {
			Type string `json:"type"`
			At   int64  `json:"at"`
			Path string `json:"path"`
		}
		if json.Unmarshal(line, &c) == nil && c.Type == "change" && strings.TrimSpace(c.Path) != "" {
			each(c.At, c.Path)
		}
	}
}
