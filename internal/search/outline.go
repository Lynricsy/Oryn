package search

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// outlineTextRunes 是目录里一次提问最多带的字数：只用来预览。
const outlineTextRunes = 240

// outlineFiles 是一次提问最多列出的改过的文件：只用来画图标、写名字。
const outlineFiles = 3

// ThreadOutline 列出活动分支上主人的每一次提问，按 seq 升序。连着发的几条算一次，取第一条；别的线程、定时任务等
// 自动发来的消息不算提问，也不出现在结果里。线程不存在时返回 sql.ErrNoRows。
//
// 要把整条对话读一遍，期限比搜索长。同一条线程、同一个位置同时来几个请求只读一遍；来要的都走了才停。
func (s *Service) ThreadOutline(ctx context.Context, threadID string) (apigen.ThreadOutline, error) {
	head, err := s.st.Reader().GetThreadEntryCursor(ctx, threadID)
	if err != nil {
		return apigen.ThreadOutline{}, err
	}
	return s.outlines.get(ctx, outlineKey{threadID, head.LastSeq, deref(head.LeafEntryID)}, head.LeafEntryID)
}

// outlineTimeout 是读一遍对话目录的期限：几百 MB 的对话在慢盘上第一次要读十几秒。每页各占一次读连接，不一直占着。
const outlineTimeout = 20 * time.Second

// ErrOutlineTimeout 是对话太长，期限内没读完。
var ErrOutlineTimeout = errors.New("outline timed out")

// outlines 是正在读的对话目录。
type outlines struct {
	timeout time.Duration
	read    func(ctx context.Context, threadID string, leaf *string) (apigen.ThreadOutline, error)
	mu      sync.Mutex
	runs    map[outlineKey]*outlineRun
}

// outlineKey 带上写到哪一条、停在哪条分支：之后又写了新条目的请求不能等旧的那一遍。
type outlineKey struct {
	thread string
	seq    int64
	leaf   string
}

type outlineRun struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiting int
	res     apigen.ThreadOutline
	err     error
}

func newOutlines(st *store.Store) *outlines {
	return &outlines{
		timeout: outlineTimeout, runs: map[outlineKey]*outlineRun{},
		read: func(ctx context.Context, threadID string, leaf *string) (apigen.ThreadOutline, error) {
			return readOutline(ctx, st, threadID, leaf)
		},
	}
}

func (o *outlines) get(ctx context.Context, key outlineKey, leaf *string) (apigen.ThreadOutline, error) {
	o.mu.Lock()
	run := o.runs[key]
	if run == nil {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), o.timeout)
		run = &outlineRun{done: make(chan struct{}), cancel: cancel}
		o.runs[key] = run
		go func() {
			defer cancel()
			run.res, run.err = o.scan(rctx, key.thread, leaf)
			o.mu.Lock()
			o.drop(key, run)
			o.mu.Unlock()
			close(run.done)
		}()
	}
	run.waiting++
	o.mu.Unlock()
	select {
	case <-run.done:
		return run.res, run.err
	case <-ctx.Done():
		o.mu.Lock()
		defer o.mu.Unlock()
		if run.waiting--; run.waiting == 0 {
			o.drop(key, run) // 停下的这一遍没有结果，后来的要重新读
			run.cancel()
		}
		return apigen.ThreadOutline{}, ctx.Err()
	}
}

// drop 在持有 mu 时调用。
func (o *outlines) drop(key outlineKey, run *outlineRun) {
	if o.runs[key] == run {
		delete(o.runs, key)
	}
}

func (o *outlines) scan(ctx context.Context, threadID string, leaf *string) (res apigen.ThreadOutline, err error) {
	defer func() { // 不在请求自己的 goroutine 里，接口层的 recover 管不到
		if p := recover(); p != nil {
			err = fmt.Errorf("outline: panic: %v", p)
		}
	}()
	res, err = o.read(ctx, threadID, leaf)
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		slog.Warn("search: 对话目录超过期限", "thread", threadID, "timeout", o.timeout, "err", err)
		return res, ErrOutlineTimeout
	}
	return res, err
}

func readOutline(ctx context.Context, st *store.Store, threadID string, leaf *string) (apigen.ThreadOutline, error) {
	res := apigen.ThreadOutline{Turns: []apigen.ThreadOutlineTurn{}}
	rq := st.Reader()
	links, err := st.MainBranchLinks(ctx, threadID, math.MaxInt64)
	if err != nil {
		return res, err
	}
	branch := map[int64]struct{}{}
	for _, e := range transcript.ActiveBranch(links, leaf) {
		branch[e.Seq] = struct{}{}
	}
	asking := false
	editing := map[string]string{}   // 还没看到结果的改文件调用 → 参数里的路径
	touched := map[string]struct{}{} // 这一轮改过的文件
	var busy busyTime
	for after := int64(0); ; {
		rows, err := rq.ListThreadTalkPayloads(ctx, db.ListThreadTalkPayloadsParams{ThreadID: threadID, AfterSeq: after, Limit: findPage})
		if err != nil {
			return res, err
		}
		for _, r := range rows {
			// 解析正文也算在期限里；调用方已经走了就停
			if err := ctx.Err(); err != nil {
				return res, err
			}
			after = r.Seq
			if _, ok := branch[r.Seq]; !ok {
				continue
			}
			m, ok := transcript.TalkOf(transcript.Entry{Seq: r.Seq, EntryID: r.EntryID, Type: "message", Payload: r.Payload})
			if !ok {
				continue
			}
			if m.Role == "toolResult" {
				path, edits := editing[m.ResultOf]
				delete(editing, m.ResultOf)
				if len(res.Turns) == 0 || !edits && !m.Applied {
					continue
				}
				var files []string
				if edits { // 别的工具的结果也可能带 path
					files = m.LandedFiles()
				}
				if !m.Applied && m.Failed && len(files) == 0 {
					continue
				}
				if len(files) == 0 && path != "" {
					files = []string{path}
				}
				last := &res.Turns[len(res.Turns)-1]
				last.Edited = true
				for _, f := range files {
					touch(touched, last, f)
				}
				continue
			}
			maps.Copy(editing, m.EditCalls)
			if m.Owner && !asking {
				t := apigen.ThreadOutlineTurn{EntryID: r.EntryID, Seq: r.Seq, Text: clip(collapseSpace(m.Question), outlineTextRunes)}
				if r.Ts > 0 {
					t.At = &r.Ts
				}
				res.Turns = append(res.Turns, t)
				clear(touched)
			}
			asking = m.Owner
			if len(res.Turns) == 0 {
				continue
			}
			last := &res.Turns[len(res.Turns)-1]
			if ms := busy.step(m, r.Ts); ms > 0 {
				last.TookMs = new(ms + deref(last.TookMs))
			}
			last.Chars += int64(m.Chars)
			if m.Role == "assistant" {
				// 只看这一轮最后一条回复：中途出错、之后接着做完的不算
				last.Stopped = nil
				if m.StopReason == "error" || m.StopReason == "aborted" {
					stopped := apigen.ThreadOutlineTurnStopped(m.StopReason)
					last.Stopped = &stopped
				}
			}
		}
		if len(rows) < findPage {
			return res, nil
		}
	}
}

// touch 记下这一轮改过的一个文件。结果里多是绝对路径，偶尔只有参数里的相对路径：对得上的算同一个。
func touch(seen map[string]struct{}, t *apigen.ThreadOutlineTurn, path string) {
	if _, ok := seen[path]; ok {
		return
	}
	for p := range seen {
		if strings.HasSuffix(p, "/"+path) || strings.HasSuffix(path, "/"+p) {
			return
		}
	}
	seen[path] = struct{}{}
	t.Files = new(len(seen))
	if len(t.Paths) < outlineFiles {
		t.Paths = append(t.Paths, path)
	}
}

// busyTime 数 agent 干活的时间：每条回复离上一条消息多久。停下来等下一句话的空档不算；回复还要接着调工具时来的插话，
// 前面那段仍算。
type busyTime struct {
	at      int64
	working bool
}

func (b *busyTime) step(m transcript.Talk, ts int64) (ms int64) {
	if b.at > 0 && ts > b.at && (m.Role == "assistant" || b.working) {
		ms = ts - b.at
	}
	if ts > 0 {
		b.at = ts
	}
	b.working = m.Role == "assistant" && m.StopReason == "toolUse"
	return ms
}

func deref[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}

func clip(s string, runes int) string {
	if utf8.RuneCountInString(s) <= runes {
		return s
	}
	return string([]rune(s)[:runes])
}
