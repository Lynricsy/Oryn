package orbdrt

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/omprpc"
)

func (r *Runtime) handleProcTop(w http.ResponseWriter, req *http.Request) {
	// runner 的 /proc 属于用户自己的主机，不能把全机进程当成 orb 资源。
	if r.runner != nil || r.cfg.Coordinator {
		writeErr(w, errf(http.StatusNotFound, "not_found", "no such route"))
		return
	}
	q := req.URL.Query()
	limit := 10
	if q.Has("limit") {
		n, err := strconv.Atoi(q.Get("limit"))
		if err != nil || n < 1 {
			writeErr(w, badRequest("invalid limit"))
			return
		}
		limit = min(n, 50)
	}
	order := q.Get("sort")
	if q.Has("sort") && order != "cpu" && order != "rss" {
		writeErr(w, badRequest("invalid sort"))
		return
	}
	rows, err := r.sampleProcesses(req.Context(), order == "rss", limit)
	if err != nil {
		if req.Context().Err() == nil {
			writeErr(w, errf(http.StatusInternalServerError, "internal", "cannot sample processes"))
		}
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, apigen.OrbProcTop{Processes: rows})
}

func (r *Runtime) sampleProcesses(ctx context.Context, byRSS bool, limit int) ([]apigen.OrbProcess, error) {
	root := filepath.Dir(r.cfg.ProcStat)
	start := time.Now()
	before, err := readProcStats(ctx, root)
	if err != nil {
		return nil, err
	}
	// 与采样间隔并行查询，只消费窗口内已到达的应答，绝不等忙碌的 Core。
	queries := r.queryTerminals()
	for _, query := range queries {
		defer query.close()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(time.Second):
	}
	elapsed := time.Since(start)
	after, err := readProcStats(ctx, root)
	if err != nil {
		return nil, err
	}
	rows := rankProcesses(before, after, elapsed, byRSS, limit)
	roots := r.procRoots()
	terminals := make(map[int]apigen.OrbProcessOwner)
	for _, query := range queries {
		query.collect(terminals)
	}
	for i := range rows {
		rows[i].Name = exeName(root, rows[i].Pid)
		rows[i].Owner = procOwner(rows[i].Pid, after, roots, terminals)
	}
	return rows, nil
}

// exeName 是进程可执行文件的文件名。不用 comm 和 cmdline：进程能自己改写它们（Node 设 process.title 后 comm 形如
// `npm exec demo -`，带出参数）。读不到（其他用户的进程、内核线程、已退出）或内存里的匿名文件（名字由进程自取）时返回空串，
// 不拿 comm 兜底。
func exeName(root string, pid int) string {
	exe, err := os.Readlink(filepath.Join(root, strconv.Itoa(pid), "exe"))
	if err != nil || strings.HasPrefix(exe, "/memfd:") {
		return ""
	}
	return filepath.Base(strings.TrimSuffix(exe, " (deleted)"))
}

type procStat struct {
	ppid, sid    int
	state        byte // R / S / D / T / Z …
	tty          bool
	start, ticks uint64
	rss          int64
}

func readProcStats(ctx context.Context, root string) (map[int]procStat, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	stats := make(map[int]procStat, len(entries))
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 || !entry.IsDir() {
			continue
		}
		// 进程可能已退出或不可读。
		data, err := os.ReadFile(filepath.Join(root, entry.Name(), "stat"))
		if err != nil {
			continue
		}
		if s, ok := parseProcStat(data); ok {
			stats[pid] = s
		}
	}
	return stats, nil
}

func parseProcStat(data []byte) (procStat, bool) {
	// comm 内可以有空格和右括号；最后一个右括号之后从第 3 列 state 开始。
	r := bytes.LastIndexByte(data, ')')
	if r < 0 {
		return procStat{}, false
	}
	f := bytes.Fields(data[r+1:])
	if len(f) < 22 {
		return procStat{}, false
	}
	ppid, e1 := strconv.Atoi(string(f[1]))
	sid, e6 := strconv.Atoi(string(f[3]))
	user, e2 := strconv.ParseUint(string(f[11]), 10, 64)
	system, e3 := strconv.ParseUint(string(f[12]), 10, 64)
	start, e4 := strconv.ParseUint(string(f[19]), 10, 64)
	pages, e5 := strconv.ParseInt(string(f[21]), 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || e5 != nil || e6 != nil || pages < 0 {
		return procStat{}, false
	}
	return procStat{ppid: ppid, sid: sid, state: f[0][0], tty: string(f[4]) != "0",
		start: start, ticks: user + system, rss: pages * int64(os.Getpagesize())}, true
}

func rankProcesses(before, after map[int]procStat, elapsed time.Duration, byRSS bool, limit int) []apigen.OrbProcess {
	rows := make([]apigen.OrbProcess, 0, len(after))
	for pid, cur := range after {
		row := apigen.OrbProcess{Pid: pid, RssBytes: cur.rss}
		// 新进程或复用的 PID 没有可比的起点，仍可参与内存排行。
		if prev, ok := before[pid]; ok && cur.start == prev.start && cur.ticks >= prev.ticks {
			row.CPUPct = float32(float64(cur.ticks-prev.ticks) * 100 / procUserHZ / elapsed.Seconds())
		}
		rows = append(rows, row)
	}
	slices.SortFunc(rows, func(a, b apigen.OrbProcess) int {
		cpu, rss := cmp.Compare(b.CPUPct, a.CPUPct), cmp.Compare(b.RssBytes, a.RssBytes)
		if byRSS {
			cpu, rss = rss, cpu
		}
		return cmp.Or(cpu, rss, cmp.Compare(a.Pid, b.Pid))
	})
	return rows[:min(limit, len(rows))]
}

func (r *Runtime) procRoots() map[int]apigen.OrbProcessOwner {
	roots := make(map[int]apigen.OrbProcessOwner)
	if s := r.svc; s != nil {
		s.mu.Lock()
		for name, sv := range s.svcs {
			if sv.pid > 0 {
				roots[sv.pid] = apigen.OrbProcessOwner{Kind: apigen.OrbProcService, ServiceName: &name}
			}
		}
		s.mu.Unlock()
	}
	for _, t := range r.threadList() {
		t.mu.Lock()
		if t.proc != nil {
			roots[t.proc.pid] = apigen.OrbProcessOwner{Kind: apigen.OrbProcAgent, ThreadID: &t.id}
		}
		t.mu.Unlock()
	}
	return roots
}

func procOwner(pid int, stats map[int]procStat, roots, terminals map[int]apigen.OrbProcessOwner) apigen.OrbProcessOwner {
	var terminal apigen.OrbProcessOwner
	tty := false
	// 只给能沿父链回到对应 Core 的进程认领终端；断链、循环或父 PID 复用都停止。
	cur := pid
	for range len(stats) {
		s, ok := stats[cur]
		if !ok {
			break
		}
		if owner, ok := roots[cur]; ok {
			if owner.Kind != apigen.OrbProcAgent || cur == pid {
				return owner
			}
			if terminal.ThreadID != nil && *terminal.ThreadID == *owner.ThreadID {
				return terminal
			}
			owner.Kind = apigen.OrbProcBackground
			if tty {
				owner.Kind = apigen.OrbProcTerminal
			}
			return owner
		}
		if terminal.ThreadID == nil {
			terminal = terminals[cur]
		}
		tty = tty || s.tty
		if s.ppid == 0 || stats[s.ppid].start > s.start {
			break
		}
		cur = s.ppid
	}
	return apigen.OrbProcessOwner{Kind: apigen.OrbProcOther}
}

// terminalQuery 复用 orbd 内部应答通道。命令不带对外的 head.ID，进程退出时不向控制面合成失败应答。
type terminalQuery struct {
	p            *proc
	id, threadID string
	ch           chan omprpc.Envelope
}

func startTerminalQuery(p *proc, threadID string) terminalQuery {
	q := terminalQuery{p: p, id: initIDPrefix + rand.Text(), threadID: threadID, ch: make(chan omprpc.Envelope, 1)}
	p.mu.Lock()
	p.waiters[q.id] = q.ch
	p.mu.Unlock()
	line, _ := json.Marshal(cmdHead{Type: "terminal_list", ID: q.id})
	p.cmds.push(queuedCommand{line: line})
	return q
}

// queryTerminals 向每个就绪的 omp 发一条 terminal_list；调用方负责 close。
func (r *Runtime) queryTerminals() []terminalQuery {
	var queries []terminalQuery
	for _, t := range r.threadList() {
		t.mu.Lock()
		p := t.proc
		t.mu.Unlock()
		if p != nil && p.isReady() {
			queries = append(queries, startTerminalQuery(p, t.id))
		}
	}
	return queries
}

func (q terminalQuery) close() {
	q.p.mu.Lock()
	delete(q.p.waiters, q.id)
	q.p.mu.Unlock()
}

func (q terminalQuery) collect(owners map[int]apigen.OrbProcessOwner) {
	select {
	case env := <-q.ch:
		for _, term := range runningTerminals(env) {
			kind := apigen.OrbProcTerminal
			if term.Kind == "background" {
				kind = apigen.OrbProcBackground
			}
			owners[term.Pid] = apigen.OrbProcessOwner{Kind: kind, ThreadID: new(q.threadID), TerminalID: new(term.TerminalID)}
		}
	default:
	}
}

// terminalInfo 是 terminal_list 应答里用得到的字段。State 只有 agent 用终端工具开的会话才有：starting / idle（停在提示符上）/
// busy / input（等人答密码、主机密钥）。
type terminalInfo struct {
	Pid                     int
	Kind, TerminalID, State string
	Running                 bool
}

// runningTerminals 取应答里还开着的终端；失败的应答当作没有。
func runningTerminals(env omprpc.Envelope) []terminalInfo {
	var reply struct {
		Data struct{ Terminals []terminalInfo }
	}
	if !env.OK() || json.Unmarshal(env.Raw, &reply) != nil {
		return nil
	}
	return slices.DeleteFunc(reply.Data.Terminals, func(t terminalInfo) bool { return !t.Running || t.Pid <= 0 })
}
