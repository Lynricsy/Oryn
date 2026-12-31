package orbdrt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 撤回一轮的文件改动之前必须知道、而两棵树说不出来的事：这一轮里 HEAD 有没有因为切换、拉取、合并、重置而移动
// （那样整个分支的差异都会算成这一轮的改动），以及同一时间还有谁在写。拍摄时记下，撤回时只认记过的。

// headMark 是某一刻 HEAD 与它的移动记录（reflog）写到了哪里。
type headMark struct {
	Head string `json:"head,omitempty"`
	Size int64  `json:"size,omitempty"`
	// Tail 是 Size 之前最后一小段的摘要：移动记录被清理重写过时对不上，位置就不能用了
	Tail  string `json:"tail,omitempty"`
	Rules string `json:"rules,omitempty"` // 见 outsideRules
	At    int64  `json:"at,omitempty"`    // unix 纳秒

	log string
}

const headTailBytes = 256

func (r *Runtime) headMark(ctx context.Context, top string) (*headMark, error) {
	at := time.Now().UnixNano()
	head, err := r.revParse(ctx, top, "HEAD^{commit}")
	if err != nil {
		return nil, err
	}
	out, _, err := r.gitOK(ctx, top, nil, 64<<10, "rev-parse", "--path-format=absolute", "--git-path", "logs/HEAD")
	if err != nil {
		return nil, err
	}
	m := &headMark{Head: head, At: at, log: strings.TrimSuffix(string(out), "\n")}
	if m.Rules, err = r.outsideRules(ctx, top); err != nil {
		return nil, err
	}
	f, err := os.Open(m.log)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	} else if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	m.Size = st.Size()
	m.Tail, err = tailSum(f, m.Size)
	return m, err
}

// outsideRules 是树里看不到的忽略规则（info/exclude 与 core.excludesFile）的摘要：它们改了之后，本来看不见的文件会像是新建的。
func (r *Runtime) outsideRules(ctx context.Context, top string) (string, error) {
	out, _, err := r.gitOK(ctx, top, nil, 64<<10, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	if err != nil {
		return "", err
	}
	files := []string{strings.TrimSuffix(string(out), "\n")}
	res, err := r.git(ctx, top, nil, 64<<10, "config", "--type=path", "--get", "core.excludesFile")
	switch {
	case err != nil:
		return "", err
	case res.code == 0:
		p := strings.TrimSuffix(string(res.out), "\n")
		if !filepath.IsAbs(p) {
			p = filepath.Join(top, p)
		}
		files = append(files, p)
	default:
		files = append(files, filepath.Join(r.home, ".config", "git", "ignore"))
	}
	h := sha256.New()
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		fmt.Fprintf(h, "%d\n%s", len(b), b)
	}
	return hex.EncodeToString(h.Sum(nil)[:8]), nil
}

func tailSum(f io.ReaderAt, size int64) (string, error) {
	b := make([]byte, min(size, headTailBytes))
	if _, err := f.ReadAt(b, size-int64(len(b))); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8]), nil
}

// headMoved 报告 from 到 to 之间 HEAD 有没有因提交以外的原因换到别的提交。说不清的（没有移动记录、记录被清理过）都算移动过。
func headMoved(from, to *headMark) bool {
	if from.Size == 0 && to.Size == 0 {
		return from.Head != to.Head
	}
	return !walkHead(from, to, func(old, next, why string) bool {
		// omp 的提交工具只写「commit」，没有标题
		return old == next || why == "commit" || strings.HasPrefix(why, "commit:") || strings.HasPrefix(why, "commit (initial):") || strings.HasPrefix(why, "commit (amend):")
	})
}

// walkHead 只读两次拍摄之间的完整记录，核对两端和每一步的连续性。返回 false 时不能采用部分结果。
func walkHead(from, to *headMark, visit func(old, next, why string) bool) bool {
	if from.Size < 0 || to.Size < from.Size || to.Size-from.Size > 4<<20 {
		return false
	}
	f, err := os.Open(to.log)
	if err != nil {
		return false
	}
	defer f.Close()
	for _, mark := range []*headMark{from, to} {
		if sum, err := tailSum(f, mark.Size); err != nil || (mark.Size > 0 && sum != mark.Tail) {
			return false
		}
	}
	b, err := io.ReadAll(io.NewSectionReader(f, from.Size, to.Size-from.Size))
	if err != nil || int64(len(b)) != to.Size-from.Size {
		return false
	}
	at := from.Head
	for line := range bytes.Lines(b) {
		ids, why, _ := strings.Cut(strings.TrimSuffix(string(line), "\n"), "\t")
		f := strings.SplitN(ids, " ", 3)
		if len(f) != 3 || !commitHashRe.MatchString(f[1]) {
			return false
		}
		if strings.Trim(f[0], "0") == "" { // 第一个提交之前
			f[0] = ""
		}
		if f[0] != at || !visit(at, f[1], why) {
			return false
		}
		at = f[1]
	}
	return at == to.Head
}

const (
	maxSavedPaths = 100
	maxSavedBytes = 8 << 10
	maxOwnerSaves = 10000
)

// turnSpans 记着各线程正在进行的一轮，以及这期间主人经 Oryn 改过的路径。只在内存里：orbd 重启时 agent 也一起重启，
// 接不上的一轮按「有别人在写」处理。零值可用。
type turnSpans struct {
	mu      sync.Mutex
	spans   map[string]*turnSpan
	seq     int
	saves   []ownerSave
	active  map[string]int // 正在写的
	dropped bool           // saves 满过，不再可信
	waiting atomic.Int32   // 正等着开始的轮数
}

type turnSpan struct {
	from, to int // to 为 0 表示还没结束
	at       time.Time
}

type ownerSave struct {
	seq  int
	path string
}

func (s *turnSpans) begin(thread string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.spans == nil {
		s.spans = map[string]*turnSpan{}
	}
	s.seq++
	s.spans[thread] = &turnSpan{from: s.seq, at: time.Now()}
	if !s.openLocked(thread) {
		s.saves, s.dropped = nil, false
	}
}

func (s *turnSpans) openLocked(except string) bool {
	for id, sp := range s.spans {
		if id != except && sp.to == 0 {
			return true
		}
	}
	return false
}

// lockTurnStart 在新一轮开始时共享 r.undoMu（由调用方放开）。扩展等不及就会让这一轮照常开始，
// 所以还没开始写的撤回看到有人在等就让路，已经在写的很快写完。
func (r *Runtime) lockTurnStart() {
	r.turns.waiting.Add(1)
	defer r.turns.waiting.Add(-1)
	r.undoMu.RLock()
}

// turnFresh 之内起拍、还没收尾的一轮才算在跑。更早的由控制面判断：它看过没有线程在跑才转来请求，路上用不了这么久。
// 有的一轮不会收尾（有后台任务时 `/clear`），不能让它一直挡着。
const turnFresh = time.Minute

// running 报告有没有哪个线程刚开始一轮。
func (s *turnSpans) running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sp := range s.spans {
		if sp.to == 0 && time.Since(sp.at) < turnFresh {
			return true
		}
	}
	return false
}

// stop 在线程的 agent 进程退出时调用：没收尾的一轮就算到这里。
func (s *turnSpans) stop(thread string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sp := s.spans[thread]; sp != nil && sp.to == 0 {
		s.seq++
		sp.to = s.seq
	}
}

// drop 在线程的 agent 进程重新启动时调用：旧进程没收尾的一轮不再算在跑。
func (s *turnSpans) drop(thread string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.spans, thread)
}

// saved 记下主人改了这些路径（绝对路径）；没有哪一轮在跑时不记。
func (s *turnSpans) saved(paths ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.openLocked("") {
		return
	}
	s.seq++
	for _, p := range paths {
		if len(s.saves) == maxOwnerSaves {
			s.dropped = true
			return
		}
		s.saves = append(s.saves, ownerSave{seq: s.seq, path: p})
	}
}

// saving 在写入前后各记一次：无论这一轮的首尾拍摄落在写入的哪一侧都不漏。用法 `defer s.saving(p)()`。
func (s *turnSpans) saving(paths ...string) func() {
	hold := func(n int) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.active == nil {
			s.active = map[string]int{}
		}
		for _, p := range paths {
			if s.active[p] += n; s.active[p] == 0 {
				delete(s.active, p)
			}
		}
	}
	hold(1)
	s.saved(paths...)
	return func() {
		s.saved(paths...)
		hold(-1)
	}
}

// turnOthers 是一轮期间别人写过什么：saved 是主人经 Oryn 存过的绝对路径，all 表示记不全，shared 表示有别的线程同时在跑。
type turnOthers struct {
	saved       []string
	all, shared bool
}

func (s *turnSpans) end(thread string) turnOthers {
	s.mu.Lock()
	defer s.mu.Unlock()
	sp := s.spans[thread]
	if sp == nil {
		return turnOthers{all: true, shared: true}
	}
	s.seq++
	sp.to = s.seq
	o := turnOthers{all: s.dropped}
	for id, other := range s.spans {
		if id != thread && (other.to == 0 || other.to > sp.from) {
			o.shared = true
		}
	}
	for _, w := range s.saves {
		if w.seq > sp.from {
			o.saved = append(o.saved, w.path)
		}
	}
	for p := range s.active { // 上传得久的，整轮都落在它中间
		o.saved = append(o.saved, p)
	}
	return o
}

// under 是落在仓库 top 里的存过的路径（仓库内相对路径）；太多时只给 "."，表示哪个文件都可能。
func (o turnOthers) under(top string) []string {
	if o.all {
		return []string{"."}
	}
	var out []string
	n := 0
	for _, p := range o.saved {
		rel, ok := relTo(top, p)
		if !ok {
			if _, in := relTo(p, top); !in {
				continue
			}
			rel = "." // 动的是装着整个仓库的目录
		}
		if rel = filepath.ToSlash(rel); !slices.Contains(out, rel) {
			out = append(out, rel)
			n += len(rel)
		}
		if rel == "." || len(out) > maxSavedPaths || n > maxSavedBytes {
			return []string{"."}
		}
	}
	return out
}

// savedPath 报告 path 是不是主人存过的（或在存过的目录里）。
func savedPath(saved []string, path string) bool {
	return slices.ContainsFunc(saved, func(s string) bool {
		return s == "." || s == path || strings.HasPrefix(path, s+"/")
	})
}

// turnNote 是一次拍摄随树一起记下的情况。
type turnNote struct {
	head              *headMark
	others            turnOthers
	thread            string
	segment, previous string
}
