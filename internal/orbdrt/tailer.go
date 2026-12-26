package orbdrt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/sessiondigest"
)

// entries.append 批次上限：编码后字节与行数。单行超过 maxBatchBytes 时单独成批。
// 控制面把每批放进一个事务、占着唯一的 DB 连接：行数封顶 100，追补积压时每批事务足够短，不让其它读写排队。
const (
	maxBatchBytes = 4 << 20
	maxBatchLines = 100
	// maxEntryLine 是可复制的单行上限（JSON 字符串编码后），取「单独一行成批仍能放进一条 ctl 行」的最大值。
	// 更长的行无法经 entries.append 送达：复制在该行之前停住，游标不越过它（不丢、不确认），
	// 并以 notice 帧告知线程（见 appendFrom）。直到该文件被重写（reset）之前，其后的行也不会复制——
	// 保持「已确认的偏移之前的内容都已入库」这一条持久真相不变。
	maxEntryLine = link.MaxCtlLineBytes - 2<<20
	// artifactDepth 是会话产物子目录内查找 *.jsonl 的最大深度。
	artifactDepth = 4
	// commitJournal 是 Core 选择性提交的改动日志（`commit/selective/journal.ts`），写在主会话产物目录顶层，
	// 子 agent 共用它。Core 的子 agent id 分配器不保留 `changes`，根级子 agent 取这个名字时它的会话转录
	// 也写在同一路径，所以按内容区分（见 commitJournalKind），不按文件名一刀切。
	commitJournal = "changes.jsonl"
)

// entryLineLimit 是实际使用的单行上限（测试可调小）。
var entryLineLimit = maxEntryLine

// tailer 把线程会话目录下的 JSONL 行复制到控制面（计划 C2 entries.*、H4.2）。
// 一个线程一个 goroutine，所有文件按序串行同步：同一 file 的 append 请求天然串行。
//
// 变化靠 fsnotify 驱动：事件路径记下来、短暂去抖后只同步被写的文件；出现新建、删除、改名（目录结构可能变了）时才重新
// 列目录。全量核对（列目录 + 逐个 Stat）只是兜底：agent 在跑时每 ReconcileInterval 一次，agent 停了降到
// tailIdleFactor 倍，只有 fsnotify 不可用或有目录没能监视时才按 PollInterval 轮询。以前每个 tailer 每 2s 全量扫一遍，
// 空闲线程也照做，长寿命线程与同机多 orb 一起反复占用共享磁盘的元数据 I/O。
type tailer struct {
	t       *thread
	trigger chan struct{}
	flushCh chan chan struct{}

	files   map[string]*tfile
	cursors map[string]apigen.LinkCtlEntryCursor
	watched map[string]bool
	watcher *fsnotify.Watcher
	// listed 是最近一次列目录得到的文件（相对路径）；写事件只对其中的文件做增量同步。
	listed map[string]bool
	// recheck 是首行还没写完、尚未判定是不是改动日志的 changes.jsonl（相对路径）：它们的写事件触发重新列目录。
	recheck map[string]bool
	// degraded 表示上次列目录时有目录没能监视（或没有 fsnotify）：只能靠 PollInterval 轮询发现变化。
	degraded bool

	// evMu 保护 watchLoop 记下、run 取走的事件：路径 → 合并的操作；evRelist 表示要重新列目录（事件队列溢出等）。
	evMu     sync.Mutex
	evPaths  map[string]fsnotify.Op
	evRelist bool

	// fullScans 是全量核对（列目录）的次数，测试据此断言空闲时不做周期全量扫描。
	fullScans atomic.Int64

	// embedSHA 缓存快照过的文件版本 → sha256（M51，embeds.go）：重发（游标不符、reset）时不重复复制。只归 run 的 goroutine。
	embedSHA map[embedKey]string
}

const (
	// tailDebounce 是事件去抖窗口：一次写入常带来一串事件，合并后再同步。
	tailDebounce = 50 * time.Millisecond
	// tailIdleFactor 是 agent 停止后全量核对间隔相对 ReconcileInterval 的倍数（没有进程在写，变化只会来自外部）。
	tailIdleFactor = 5
	// tailMaxEvents 是两次同步之间记下的事件路径上限，超出时改为重新列目录（内存有界）。
	tailMaxEvents = 1024
	// maxConcurrentTailScans 是同一 orbd 上同时列目录的 tailer 上限（重连后全部线程同时核对时排队）。
	maxConcurrentTailScans = 4
)

type tfile struct {
	offset       int64 // 服务端已确认的偏移
	ino          uint64
	resetPending bool
	// blocked 非 nil：offset 处是一条超过上限的行，复制停在这里，直到文件被重写。
	blocked *blockedLine
}

// blockedLine 是复制停住的超长行。
type blockedLine struct {
	offset int64
	size   int64
}

func newTailer(t *thread) *tailer {
	return &tailer{
		t:       t,
		trigger: make(chan struct{}, 1),
		flushCh: make(chan chan struct{}),
		files:   map[string]*tfile{},
		watched: map[string]bool{},
		listed:  map[string]bool{},
		recheck: map[string]bool{},
		evPaths: map[string]fsnotify.Op{},
	}
}

func (tl *tailer) kick() {
	select {
	case tl.trigger <- struct{}{}:
	default:
	}
}

// flush 请求一次完整同步并等待其完成；ctx 先结束时返回假。
func (tl *tailer) flush(ctx context.Context) bool {
	done := make(chan struct{})
	select {
	case tl.flushCh <- done:
	case <-ctx.Done():
		return false
	}
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

// entriesFlushTimeout 是一次 entries.flush 的时限；到时没读完就如实答没追平，控制面之后再问。
const entriesFlushTimeout = time.Minute

// entriesFlush 把线程的会话文件读到末尾、控制面都收下之后才答追平；这台机器上没有登记这个线程时没有文件在读，等下去也不会有，同样算追平。
func (r *Runtime) entriesFlush(ctx context.Context, threadID string) apigen.LinkCtlEntriesFlushResult {
	ctx, cancel := context.WithTimeout(ctx, entriesFlushTimeout)
	defer cancel()
	for _, t := range r.threadList() {
		if t.id == threadID {
			return apigen.LinkCtlEntriesFlushResult{Current: t.tail.flush(ctx)}
		}
	}
	return apigen.LinkCtlEntriesFlushResult{Current: true}
}

func (tl *tailer) run(ctx context.Context) {
	r := tl.t.r
	if w, err := fsnotify.NewWatcher(); err == nil {
		tl.watcher = w
		defer w.Close()
		go tl.watchLoop(ctx, w)
	} else {
		r.log.Warn("fsnotify unavailable; polling only", "thread", tl.t.id, "err", err)
	}
	timer := time.NewTimer(r.cfg.PollInterval)
	defer timer.Stop()
	var waiters []chan struct{}
	for {
		c, err := r.waitConn(ctx)
		if err != nil {
			return
		}
		if err := tl.loadCursors(ctx, c); err != nil {
			if ctx.Err() != nil {
				return
			}
			if isForeignThread(err) {
				r.dropThread(tl.t)
				return
			}
			r.log.Warn("entries.cursors failed", "thread", tl.t.id, "err", err)
			if !sleepOr(ctx, c.done, time.Second) {
				return
			}
			continue
		}
		full := true // 新连接先全量核对一次
		var files []string
	inner:
		for {
			if full || len(files) > 0 {
				var err error
				if full {
					err = tl.scan(ctx, c)
				} else {
					err = tl.syncFiles(ctx, c, files)
				}
				switch {
				case err != nil:
					if ctx.Err() != nil {
						return
					}
					if isForeignThread(err) {
						r.dropThread(tl.t)
						return
					}
					r.log.Warn("entries sync failed", "thread", tl.t.id, "err", err)
					// 失败后按轮询间隔做一次全量核对重试（不依赖下一个事件）
					timer.Reset(r.cfg.PollInterval)
				case full:
					for _, w := range waiters {
						close(w)
					}
					waiters = nil
					timer.Reset(tl.reconcileEvery())
				}
				full, files = false, nil
			}
			select {
			case <-tl.trigger:
				// 去抖：一次写入的一串事件合并成一次同步
				deb := time.NewTimer(tailDebounce)
				select {
				case <-deb.C:
				case <-c.done:
					deb.Stop()
					break inner
				case <-ctx.Done():
					deb.Stop()
					return
				}
				files, full = tl.takeEvents()
			case <-timer.C:
				full = true
			case w := <-tl.flushCh:
				waiters = append(waiters, w)
				full = true
			case <-c.done:
				break inner
			case <-ctx.Done():
				return
			}
		}
	}
}

// reconcileEvery 返回到下一次全量核对的间隔。
func (tl *tailer) reconcileEvery() time.Duration {
	cfg := &tl.t.r.cfg
	switch {
	case tl.watcher == nil || tl.degraded:
		return cfg.PollInterval
	case !tl.t.agentRunning():
		return cfg.ReconcileInterval * tailIdleFactor
	default:
		return cfg.ReconcileInterval
	}
}

// watchLoop 记下事件路径（不在这里分类：watched / listed 只归 run 的 goroutine）并唤醒 run。
func (tl *tailer) watchLoop(ctx context.Context, w *fsnotify.Watcher) {
	for {
		select {
		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			if ev.Op == fsnotify.Chmod {
				continue
			}
			tl.evMu.Lock()
			if _, seen := tl.evPaths[ev.Name]; !seen && len(tl.evPaths) >= tailMaxEvents {
				tl.evRelist = true
			} else {
				tl.evPaths[ev.Name] |= ev.Op
			}
			tl.evMu.Unlock()
			tl.kick()
		case _, ok := <-w.Errors:
			if !ok {
				return
			}
			// 多为事件队列溢出：丢了哪些事件不可知，重新列目录
			tl.evMu.Lock()
			tl.evRelist = true
			tl.evMu.Unlock()
			tl.kick()
		case <-ctx.Done():
			return
		}
	}
}

// takeEvents 取走记下的事件，返回要增量同步的文件（相对路径，已排序）与是否要重新列目录（此时文件列表无意义）。
func (tl *tailer) takeEvents() ([]string, bool) {
	tl.evMu.Lock()
	evs, relist := tl.evPaths, tl.evRelist
	tl.evPaths, tl.evRelist = map[string]fsnotify.Op{}, false
	tl.evMu.Unlock()
	var files []string
	for abs, op := range evs {
		rel, err := filepath.Rel(tl.t.dir, abs)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			relist = true
			continue
		}
		rel = filepath.ToSlash(rel)
		if op&(fsnotify.Create|fsnotify.Remove|fsnotify.Rename) != 0 {
			if tl.watched[abs] && op&(fsnotify.Remove|fsnotify.Rename) != 0 {
				// 被删除或改名的目录：撤掉监视，重新列目录时（若仍需要）再按新路径加上
				_ = tl.watcher.Remove(abs)
				delete(tl.watched, abs)
			}
			if strings.HasSuffix(abs, ".jsonl") || tl.watched[abs] || isDir(abs) {
				relist = true
				continue
			}
		}
		switch {
		case tl.listed[rel]:
			files = append(files, rel)
		case tl.recheck[rel] && op&fsnotify.Write != 0:
			relist = true
		}
	}
	if relist {
		return nil, true
	}
	sort.Strings(files) // 主会话文件（`X.jsonl`）排在其产物目录（`X/…`）之前
	return files, false
}

func isDir(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.IsDir()
}

// syncFiles 增量同步事件涉及的文件。
func (tl *tailer) syncFiles(ctx context.Context, c *conn, files []string) error {
	for _, rel := range files {
		if err := tl.syncFile(ctx, c, rel); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
	}
	return nil
}

func (tl *tailer) watch(dir string) {
	if tl.watcher == nil {
		tl.degraded = true
		return
	}
	if tl.watched[dir] {
		return
	}
	if err := tl.watcher.Add(dir); err != nil {
		tl.degraded = true
		return
	}
	tl.watched[dir] = true
}

// loadCursors 以服务端游标为准重建本地偏移（重连续传）；重置未完成的文件保持重置。
func (tl *tailer) loadCursors(ctx context.Context, c *conn) error {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var res apigen.LinkCtlEntriesCursorsResult
	if err := c.ctl.Call(cctx, "entries.cursors", apigen.LinkCtlEntriesCursorsParams{ThreadID: tl.t.id}, &res); err != nil {
		return err
	}
	tl.cursors = make(map[string]apigen.LinkCtlEntryCursor, len(res.Cursors))
	for _, cur := range res.Cursors {
		tl.cursors[cur.File] = cur
	}
	for rel, f := range tl.files {
		if !f.resetPending {
			f.offset = tl.cursors[rel].Offset
		}
	}
	return nil
}

// list 返回需要复制的文件（相对路径，`/` 分隔）：顶层 *.jsonl 按名称（即创建时间）排序，
// 每个主会话文件之后紧跟其同名产物子目录内的 *.jsonl。
// 产物目录里只进入子 agent 的产物子目录：Core 把它写在该子 agent 会话文件旁、同名去掉 `.jsonl`，
// 嵌套派发逐层同理（`task/executor.ts`）。没有同名会话文件的子目录是旁路数据（`local/` 的 local://、
// `url-search/` 抓来的仓库、`blobs/`、`btw-history/` 等），不进入：其中的 *.jsonl 不是会话，
// 文件也可能成千上万，逐次扫描和 inotify 监视都白费。
// 子 agent 的产物子目录里，Core 分配的嵌套 id 都带「父 id.」前缀（`task/output-manager.ts` 的 parentPrefix），
// 只认这样的会话文件与子目录，外加该子 agent 的顾问转录；这样子 agent 恰好叫 `local` 等旁路目录名时，
// 重新进入的旁路目录里的其他 *.jsonl 也不会被当成转录。
//
// 列出时把相关目录加入 fsnotify 监视；产物目录分批读取、逐批检查 ctx（只在 ctx 结束时返回错误）。
func (tl *tailer) list(ctx context.Context) ([]string, error) {
	dir := tl.t.dir
	tl.degraded = false
	tl.watch(dir)
	ents, err := os.ReadDir(dir)
	if err != nil {
		tl.degraded = true // 会话目录还不存在：没有监视，靠轮询发现它
		return nil, nil
	}
	clear(tl.recheck)
	var mains []string
	for _, e := range ents {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			mains = append(mains, e.Name())
		}
	}
	sort.Strings(mains)
	var out []string
	for _, m := range mains {
		out = append(out, m)
		art := filepath.Join(dir, strings.TrimSuffix(m, ".jsonl"))
		st, err := os.Stat(art)
		if err != nil || !st.IsDir() {
			continue
		}
		var subs []string
		err = walkBatched(ctx, art, func(p string, d fs.DirEntry) error {
			rel, _ := filepath.Rel(dir, p)
			parent := filepath.Dir(p)
			// 位于子 agent 的产物子目录（而非主会话产物目录顶层）时，id 必须带父 id 前缀
			nested := p != art && parent != art
			prefixed := !nested || strings.HasPrefix(d.Name(), filepath.Base(parent)+".")
			if d.IsDir() {
				if p != art {
					if strings.Count(rel, string(filepath.Separator)) >= artifactDepth || !prefixed {
						return filepath.SkipDir
					}
					if st, err := os.Stat(p + ".jsonl"); err != nil || !st.Mode().IsRegular() {
						return filepath.SkipDir
					}
				}
				tl.watch(p)
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".jsonl") {
				return nil
			}
			if nested && !prefixed && !isAdvisorTranscript(name) {
				return nil
			}
			if !nested && name == commitJournal {
				if journal, decided := commitJournalKind(p); journal {
					if !decided {
						tl.recheck[filepath.ToSlash(rel)] = true
					}
					return nil
				}
			}
			subs = append(subs, filepath.ToSlash(rel))
			return nil
		}, func(string, error) error { return nil })
		if err != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		sort.Strings(subs)
		out = append(out, subs...)
	}
	return out, nil
}

// isAdvisorTranscript 对应 Core `isAdvisorTranscriptName`：`__advisor.jsonl` 或 `__advisor.<slug>.jsonl`。
// 主会话与每个子 agent 的产物目录各有一份；`__advisor-2.jsonl` 之类是被顶开的子 agent id，不是顾问。
func isAdvisorTranscript(name string) bool {
	return name == "__advisor.jsonl" || strings.HasPrefix(name, "__advisor.") && strings.HasSuffix(name, ".jsonl")
}

// journalRecordTypes 是改动日志的记录类型（Core ChangeRecord / CallRecord / CommitRecord）。
var journalRecordTypes = map[string]bool{"change": true, "call": true, "commit": true}

// commitJournalKind 按首行判断 changes.jsonl 是不是改动日志：会话转录首行是 `title` / `session` 头，
// 改动日志首行是一条记录。首行还没写完整时 journal=true、decided=false——先不复制，等它写完再判断（游标仍从 0 开始）。
// 首行超长或不是 JSON 时不像日志记录，照常复制。
func commitJournalKind(abs string) (journal, decided bool) {
	fh, err := os.Open(abs)
	if err != nil {
		return true, false
	}
	defer fh.Close()
	line, err := bufio.NewReaderSize(fh, 64<<10).ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return false, true
	}
	if err != nil {
		return true, false
	}
	var h struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(line, &h) == nil && journalRecordTypes[h.Type], true
}

// scan 是全量核对：重新列目录（占用 orbd 的核对名额），逐个同步列出的文件。
func (tl *tailer) scan(ctx context.Context, c *conn) error {
	if sem := tl.t.r.tailScans; sem != nil {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	tl.fullScans.Add(1)
	rels, err := tl.list(ctx)
	if sem := tl.t.r.tailScans; sem != nil {
		<-sem
	}
	if err != nil {
		return err
	}
	present := make(map[string]bool, len(rels))
	for _, rel := range rels {
		present[rel] = true
	}
	tl.listed = present
	for _, rel := range rels {
		if err := tl.syncFile(ctx, c, rel); err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
	}
	for rel := range tl.files {
		if !present[rel] {
			delete(tl.files, rel)
		}
	}
	return nil
}

func (tl *tailer) syncFile(ctx context.Context, c *conn, rel string) error {
	abs := filepath.Join(tl.t.dir, filepath.FromSlash(rel))
	fi, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			delete(tl.files, rel)
			return nil
		}
		return err
	}
	ino := fileID(abs, fi)
	f := tl.files[rel]
	if f == nil {
		cur := tl.cursors[rel]
		f = &tfile{offset: cur.Offset, ino: ino}
		// 本进程第一次见到这个文件：在此之前（没在运行、或重置还没告诉控制面就重启了）文件可能被重写过，
		// 新文件不一定更短，inode 也无从比较，只能比内容。之后由下面的 inode 与长度判断接手，不再重算。
		if cur.Digest != nil && cur.Offset <= fi.Size() {
			same, err := prefixMatches(ctx, abs, cur.Offset, *cur.Digest)
			if err != nil {
				return err
			}
			f.resetPending = !same
		}
		tl.files[rel] = f
	}
	if f.ino != ino {
		f.ino = ino
		f.resetPending = true
		f.blocked = nil
	}
	if fi.Size() < f.offset {
		f.resetPending = true
		f.blocked = nil
	}
	// 停在超长行上：文件未被重写之前什么也不做（内容追加不会改变那一行）。
	if b := f.blocked; b != nil {
		if f.offset == b.offset {
			return nil
		}
		f.blocked = nil // 游标被控制面改回更早的位置：重新同步到那一行
	}
	if f.resetPending {
		return tl.reset(ctx, c, rel, abs, f)
	}
	if fi.Size() > f.offset {
		return tl.appendFrom(ctx, c, rel, abs, f)
	}
	return nil
}

// prefixMatches 报告文件 abs 前 off 字节的内容校验值是否为 digest；off 不在行首即不是同一份内容。
func prefixMatches(ctx context.Context, abs string, off int64, digest string) (bool, error) {
	fh, err := os.Open(abs)
	if err != nil {
		return false, err
	}
	defer fh.Close()
	br := bufio.NewReaderSize(fh, 256<<10)
	d := sessiondigest.New()
	pos := int64(0)
	for pos < off {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		line, n, complete, err := readLine(br, entryLineLimit)
		if err != nil {
			return false, err
		}
		if !complete || line == nil { // 没有这么长，或有一行超长（不可能入库过）
			return false, nil
		}
		d.Add(line)
		pos += n
	}
	return pos == off && d.Sum() == digest, nil
}

// reset 通知服务端文件被重写，从 0 全量重发，完成后发 reset_done。
// 中途断连时 resetPending 保持为真，重连后重新开始。重发途中停在超长行上时不发 reset_done
// （否则控制面会删掉其后仍标为 stale 的旧行），保持 resetPending。
func (tl *tailer) reset(ctx context.Context, c *conn, rel, abs string, f *tfile) error {
	tl.t.r.log.Info("session file rewritten; resending", "thread", tl.t.id, "file", rel)
	if err := c.ctl.Notify("entries.reset", apigen.LinkCtlEntriesResetParams{ThreadID: tl.t.id, File: rel}); err != nil {
		return err
	}
	f.offset = 0
	if err := tl.appendFrom(ctx, c, rel, abs, f); err != nil {
		return err
	}
	if f.blocked != nil {
		return nil
	}
	if err := c.ctl.Notify("entries.reset_done", apigen.LinkCtlEntriesResetDoneParams{ThreadID: tl.t.id, File: rel}); err != nil {
		return err
	}
	f.resetPending = false
	return nil
}

// appendFrom 从 f.offset 起把完整行分批发出，直到文件末尾（不含未以 \n 结尾的残行）或一条超长行。
func (tl *tailer) appendFrom(ctx context.Context, c *conn, rel, abs string, f *tfile) error {
	fh, err := os.Open(abs)
	if err != nil {
		return err
	}
	defer fh.Close()
	for {
		var cands []lineTargets
		lines, end, blocked, err := readBatch(fh, f.offset, collectEmbeds(&cands))
		if err != nil {
			return err
		}
		if end == f.offset {
			if blocked != nil {
				tl.block(rel, f, blocked)
			}
			return nil
		}
		params := encodeAppend(tl.t.id, rel, f.offset, end, lines, tl.snapshots(ctx, cands))
		var res apigen.LinkCtlEntriesAppendResult
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		err = c.ctl.Call(cctx, "entries.append", params, &res)
		cancel()
		if err != nil {
			return err
		}
		if res.Accepted {
			f.offset = end
			continue
		}
		if res.Offset == f.offset || res.Offset < 0 {
			return fmt.Errorf("entries.append rejected at offset %d", f.offset)
		}
		tl.t.r.log.Info("entries cursor mismatch; resending", "thread", tl.t.id, "file", rel, "from", res.Offset, "had", f.offset)
		f.offset = res.Offset
		if fi, err := fh.Stat(); err == nil && res.Offset > fi.Size() {
			f.resetPending = true
			return nil
		}
	}
}

// block 把文件停在超长行上，记日志并向线程发一条 notice 帧（实时提示；条目本身不入库也不被确认）。
func (tl *tailer) block(rel string, f *tfile, b *blockedLine) {
	f.blocked = b
	tl.t.r.log.Error("session entry exceeds the replication limit; replication of this file is paused at it",
		"thread", tl.t.id, "file", rel, "offset", b.offset, "bytes", b.size, "limit", entryLineLimit)
	msg, err := json.Marshal(map[string]any{
		"type": "notice", "level": "error", "source": "oryn",
		"message": fmt.Sprintf("Oryn: a transcript entry in %s (%.1f MiB at byte %d) exceeds the %d MiB replication limit. "+
			"Replication of this session file is paused at that entry until the file is rewritten; later entries will not appear in Oryn.",
			rel, float64(b.size)/(1<<20), b.offset, entryLineLimit>>20),
	})
	if err != nil {
		return
	}
	tl.t.mu.Lock()
	epoch := tl.t.epoch
	tl.t.mu.Unlock()
	tl.t.out.push(outItem{epoch: epoch, data: msg})
	tl.t.wake()
}

// readBatch 从 off 起读取一批完整行，返回各行的 JSON 字符串编码与批末偏移。
// 遇到编码后超过 entryLineLimit 的行时批次在它之前结束，并返回该行（不越过它）。
// onLine 非 nil 时对每条纳入本批的行以（批内下标、原始字节）调用一次；它不得持有 raw。
func readBatch(fh *os.File, off int64, onLine func(int, []byte)) ([][]byte, int64, *blockedLine, error) {
	if _, err := fh.Seek(off, io.SeekStart); err != nil {
		return nil, off, nil, err
	}
	br := bufio.NewReaderSize(fh, 256<<10)
	var lines [][]byte
	end, size := off, 0
	for len(lines) < maxBatchLines && size < maxBatchBytes {
		line, n, complete, err := readLine(br, entryLineLimit)
		if err != nil {
			return nil, off, nil, err
		}
		if !complete {
			break
		}
		if line == nil { // 原文已超上限
			return lines, end, &blockedLine{offset: end, size: n}, nil
		}
		if len(bytes.TrimSpace(line)) == 0 {
			end += n
			continue
		}
		enc := encodeString(line)
		if len(enc) > entryLineLimit { // 编码后超上限
			return lines, end, &blockedLine{offset: end, size: n}, nil
		}
		if len(lines) > 0 && size+len(enc) > maxBatchBytes {
			break // 留给下一批
		}
		if onLine != nil {
			onLine(len(lines), line)
		}
		lines = append(lines, enc)
		size += len(enc)
		end += n
	}
	return lines, end, nil, nil
}

// readLine 读取一行（含 \n 的字节数为 n）。行超过 limit 时返回 line=nil（内容被丢弃）；
// 读到 EOF 仍无 \n 时 complete=false。
func readLine(br *bufio.Reader, limit int) (line []byte, n int64, complete bool, err error) {
	var buf []byte
	over := false
	for {
		chunk, rerr := br.ReadSlice('\n')
		n += int64(len(chunk))
		if !over {
			if len(buf)+len(chunk) > limit+1 {
				over, buf = true, nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		switch {
		case rerr == nil:
			if over {
				return nil, n, true, nil
			}
			return buf[:len(buf)-1], n, true, nil
		case errors.Is(rerr, bufio.ErrBufferFull):
			continue
		case errors.Is(rerr, io.EOF):
			return nil, n, false, nil
		default:
			return nil, n, false, rerr
		}
	}
}

func encodeString(b []byte) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(string(b))
	return bytes.TrimRight(buf.Bytes(), "\n")
}

// encodeAppend 手工拼出 entries.append 的 params，避免对大批次再做一次带 HTML 转义的编码。
// embeds 为空时不写该字段（旧控制面不认识它也无妨，见契约 2「旧 orbd」）。
func encodeAppend(threadID, file string, base, end int64, lines [][]byte, embeds []apigen.LinkCtlEntryEmbed) json.RawMessage {
	size := 128 + len(threadID) + len(file)
	for _, l := range lines {
		size += len(l) + 1
	}
	out := make([]byte, 0, size)
	out = append(out, `{"threadId":`...)
	out = append(out, encodeString([]byte(threadID))...)
	out = append(out, `,"file":`...)
	out = append(out, encodeString([]byte(file))...)
	out = append(out, `,"baseOffset":`...)
	out = strconv.AppendInt(out, base, 10)
	out = append(out, `,"endOffset":`...)
	out = strconv.AppendInt(out, end, 10)
	if len(embeds) > 0 {
		// 每条 target ≤ 1024 字节（JSON 转义后至多约 6KiB）、每行至多 16 条：单行批次的 embeds 不到 100KiB，在下面编译期保证的
		// 1MiB 信封余量之内；多行批次（≤ maxBatchBytes）离 ctl 行上限的余量更大
		if b, err := json.Marshal(embeds); err == nil {
			out = append(out, `,"embeds":`...)
			out = append(out, b...)
		}
	}
	out = append(out, `,"lines":[`...)
	for i, l := range lines {
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, l...)
	}
	out = append(out, "]}"...)
	return out
}

// 编译期保证：单独成批的最大单行（编码后）加 params 与 ctl 信封开销（< 1MiB）仍低于 ctl 行上限；
// 多行批次（≤ maxBatchBytes）同样如此。
const (
	_ = uint(link.MaxCtlLineBytes - maxEntryLine - (1 << 20))
	_ = uint(maxEntryLine - maxBatchBytes)
)
