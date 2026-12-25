package keep

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 还没存好的原因（SessionFiles.pending）。
const (
	pendingSaving      = "saving"
	pendingUnreachable = "unreachable"
	pendingOutdated    = "outdated"
	pendingDiskFull    = "disk_full"
	pendingQuota       = "quota"
	pendingFailed      = "failed"
)

const (
	// parallel 是同时同步的线程数：控制面重启后每台 orb 连上时都会各核对一次。
	parallel = 2
	// batchBytes 是攒在内存里、一次提交的内容：每个文件各提交一次的话，首次留存的几百个小文件就要几百次落盘。
	batchBytes = 8 << 20
	sweepEvery = time.Hour
	// diskShare 是全部留存合计至多占数据盘总容量的几分之一：数据库、仓库镜像与工作区备份也在这块盘上。
	diskShare = 10
)

var (
	errDiskFull = errors.New("keep: the data disk is below its free space floor")
	errQuota    = errors.New("keep: kept content reached its share of the data disk")
)

// noRoom 报告 err 说明这一份放不下：更小的也许还放得下，不必就此停下。
func noRoom(err error) bool { return errors.Is(err, errDiskFull) || errors.Is(err, errQuota) }

// Orbs 是 orb 本机 API 的调用口（*orbs.Service 实现）。
type Orbs interface {
	KeepCall(ctx context.Context, orbID, path string, header http.Header) (*http.Response, error)
	Subscribe(fn func(orbs.Event))
}

// Config 是 Service 的依赖。
type Config struct {
	DataDir string
	Box     Sealer
	// DiskFree 是数据盘的可用空间，MinFree 是要留出的空间（与工作区归档同一条线）。
	DiskFree func() (int64, error)
	MinFree  func() int64
	// DiskSize 是数据盘的总容量；全部留存合计不超过它的 1/diskShare。nil = 不设总量。
	DiskSize func() (int64, error)
	// Changed 在一个线程的留存有变化后调用（推送给客户端）。
	Changed func(ctx context.Context, orbID string)
	// Settle 是回合结束后等文件写完的时间，RetryMin / RetryMax 是失败后重试的间隔；缺省 1 秒、5 秒、5 分钟。
	Settle, RetryMin, RetryMax time.Duration
	Now                        func() time.Time
}

// Service 留存会话附属文件。
type Service struct {
	cfg   Config
	st    *store.Store
	o     Orbs
	blobs *blobs
	sem   chan struct{}

	mu     sync.Mutex
	ctx    context.Context // Run 之前为 nil：只记下要同步的线程
	jobs   map[string]*job
	wg     sync.WaitGroup
	closed bool
}

// job 是一个线程的同步状态。
type job struct {
	dirty, running bool
	fails          int
	retry          *time.Timer
	// etag 是上次存好时的清单标识，orbID 是它来自哪台 orb。
	etag, orbID string
}

// New 构造 Service；Run 开始同步。
func New(cfg Config, st *store.Store, o Orbs) *Service {
	if cfg.Settle == 0 {
		cfg.Settle = time.Second
	}
	if cfg.RetryMin == 0 {
		cfg.RetryMin = 5 * time.Second
	}
	if cfg.RetryMax == 0 {
		cfg.RetryMax = 5 * time.Minute
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	s := &Service{cfg: cfg, st: st, o: o, jobs: map[string]*job{}, sem: make(chan struct{}, parallel)}
	s.blobs = &blobs{st: st, box: cfg.Box, dir: filepath.Join(cfg.DataDir, DirName)}
	o.Subscribe(s.onOrbEvent)
	return s
}

// onOrbEvent 在 orb 连上时核对它上面的线程：断开期间、控制面重启之前可能有没存好的。内容没变就什么也不写。
func (s *Service) onOrbEvent(ev orbs.Event) {
	if ev.Kind != orbs.EventLinkUp || ev.OrbID == "" {
		return
	}
	rows, err := s.st.Reader().ListThreadsByOrb(context.Background(), &ev.OrbID)
	if err != nil {
		slog.Warn("keep: 读取 orb 上的线程失败", "orb", ev.OrbID, "err", err)
		return
	}
	for _, r := range rows {
		if r.Kind == threads.KindWork {
			s.Mark(r.ID)
		}
	}
}

// Run 处理同步直到 ctx 结束。
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	s.ctx = ctx
	for id, j := range s.jobs {
		if j.dirty {
			s.startLocked(id, j)
		}
	}
	s.mu.Unlock()
	tick := time.NewTicker(sweepEvery)
	defer tick.Stop()
	for {
		if err := s.blobs.sweep(ctx, s.cfg.Now()); err != nil && ctx.Err() == nil {
			slog.Warn("keep: 清理留存目录失败", "err", err)
		}
		select {
		case <-ctx.Done():
			s.mu.Lock()
			s.closed = true
			for _, j := range s.jobs {
				if j.retry != nil {
					j.retry.Stop()
				}
			}
			s.mu.Unlock()
			s.wg.Wait()
			return
		case <-tick.C:
		}
	}
}

// Mark 记下线程的附属文件可能变了，稍后同步。可在持有线程锁时调用。
func (s *Service) Mark(threadID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	j := s.jobs[threadID]
	if j == nil {
		j = &job{}
		s.jobs[threadID] = j
	}
	j.dirty = true
	if s.ctx != nil {
		s.startLocked(threadID, j)
	}
}

func (s *Service) startLocked(threadID string, j *job) {
	if j.running {
		return
	}
	if j.retry != nil {
		j.retry.Stop()
		j.retry = nil
	}
	j.running = true
	s.wg.Go(func() { s.work(s.ctx, threadID, j) })
}

func (s *Service) work(ctx context.Context, threadID string, j *job) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.cfg.Settle):
		}
		select {
		case <-ctx.Done():
			return
		case s.sem <- struct{}{}:
		}
		s.mu.Lock()
		j.dirty = false
		s.mu.Unlock()
		err := s.sync(ctx, threadID, j)
		<-s.sem
		if ctx.Err() != nil {
			return
		}
		again := s.finish(ctx, threadID, j, err)
		if !again {
			return
		}
	}
}

// finish 记下一次同步的结果；同步期间又有变化时返回 true。
func (s *Service) finish(ctx context.Context, threadID string, j *job, err error) (again bool) {
	reason := ""
	switch {
	case err == nil:
	case errors.Is(err, orbs.ErrOrbdOutdated):
		reason = pendingOutdated
	case errors.Is(err, orbs.ErrOrbNotReady):
		reason = pendingUnreachable
	case errors.Is(err, errDiskFull):
		reason = pendingDiskFull
	case errors.Is(err, errQuota):
		reason = pendingQuota
	default:
		reason = pendingFailed
		slog.Warn("keep: 留存会话附属文件失败，稍后重试", "thread", threadID, "err", err)
	}
	if err := s.setPending(ctx, threadID, reason); err != nil && ctx.Err() == nil {
		slog.Warn("keep: 记录留存状态失败", "thread", threadID, "err", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if j.dirty {
		return true
	}
	j.running = false
	switch reason {
	case "":
		j.fails = 0
	case pendingOutdated, pendingUnreachable: // 连上（或换了新 orbd）时 link_up 会再触发
	default:
		wait := min(s.cfg.RetryMin<<min(j.fails, 16), s.cfg.RetryMax)
		j.fails++
		j.retry = time.AfterFunc(wait, func() { s.Mark(threadID) })
	}
	return false
}

// setPending 记下（reason 为空时清除）「还没存好」，有变化时推送。
func (s *Service) setPending(ctx context.Context, threadID, reason string) error {
	row, err := s.st.Reader().GetKeptPending(ctx, threadID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		if reason == "" {
			return nil
		}
	case err != nil:
		return err
	case row.Reason == reason:
		return nil
	}
	if reason == "" {
		err = s.st.Q.ClearKeptPending(ctx, threadID)
	} else {
		var th db.Thread
		if th, err = s.st.Reader().GetThread(ctx, threadID); errors.Is(err, sql.ErrNoRows) {
			return nil // 线程已删除
		} else if err != nil || th.OrbID == nil {
			return err
		}
		err = s.st.Q.SetKeptPending(ctx, db.SetKeptPendingParams{ThreadID: threadID, Reason: reason, Since: s.cfg.Now().UnixMilli()})
	}
	if err == nil {
		s.changed(ctx, threadID)
	}
	return err
}

func (s *Service) changed(ctx context.Context, threadID string) {
	if s.cfg.Changed == nil {
		return
	}
	if th, err := s.st.Reader().GetThread(ctx, threadID); err == nil && th.OrbID != nil {
		s.cfg.Changed(ctx, *th.OrbID)
	}
}

// change 是一个文件待提交的改动。
type change struct {
	row  db.UpsertKeptFileParams
	keep *db.KeptFile // 沿用它已有的块（只差修改时间，或在末尾接上 blob）
	blob blob         // id 为空 = 没有新内容
	from *db.KeptFile // 与这份留存内容相同，共用它的块
	gone bool
}

func (s *Service) sync(ctx context.Context, threadID string, j *job) error {
	th, err := s.st.Reader().GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && th.OrbID == nil {
		return nil
	}
	if err != nil {
		return err
	}
	orbID := *th.OrbID
	hd := http.Header{}
	if j.orbID == orbID && j.etag != "" {
		hd.Set("If-None-Match", j.etag)
	}
	resp, err := s.o.KeepCall(ctx, orbID, "/keep/files?"+url.Values{"thread": {threadID}}.Encode(), hd)
	if err != nil {
		var oe *orbs.OrbdError
		if errors.As(err, &oe) && oe.Status == http.StatusNotFound {
			return nil // 会话还没有开始
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return nil
	}
	var list apigen.OrbKeepFileList
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return fmt.Errorf("list session files: %w", err)
	}
	rows, err := s.st.Reader().ListKeptFiles(ctx, threadID)
	if err != nil {
		return err
	}
	have := make(map[string]db.KeptFile, len(rows))
	for _, r := range rows {
		have[r.Path] = r
	}
	missing, err := s.missing(ctx, threadID)
	if err != nil {
		return err
	}
	var pending []change
	var size int64
	wrote := false
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		err := s.commit(ctx, pending)
		for _, c := range pending {
			if err != nil {
				s.blobs.drop(c.blob)
			} else {
				s.blobs.settle(c.blob)
			}
		}
		pending, size, wrote = nil, 0, wrote || err == nil
		return err
	}
	var failed error
	for _, f := range list.Files {
		old, ok := have[f.Path]
		delete(have, f.Path)
		if ok && old.Size == f.Size && old.MtimeMs == f.MtimeMs && !missing[f.Path] && !old.NotRestored {
			continue
		}
		var prev *db.KeptFile
		if ok && !missing[f.Path] { // 内容不在了的，整份重新取
			prev = &old
		}
		c, err := s.fetch(ctx, orbID, threadID, f, prev)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, orbs.ErrOrbNotReady) {
				failed = err
				break
			}
			failed = errors.Join(failed, fmt.Errorf("%s: %w", f.Path, err)) // 一个文件取不回来、放不下，不耽误其它的
			continue
		}
		pending = append(pending, c)
		if size += c.blob.size; size >= batchBytes {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if failed == nil {
		for p, old := range have {
			if old.NotRestored {
				continue // 环境里没有它，是因为没能写回
			}
			pending = append(pending, change{row: db.UpsertKeptFileParams{ThreadID: threadID, Path: p}, gone: true})
		}
	}
	if err := flush(); err != nil {
		return err
	}
	if wrote {
		s.changed(ctx, threadID)
	}
	if failed == nil {
		j.etag, j.orbID = resp.Header.Get("ETag"), orbID
	}
	return failed
}

// fetch 取回一个文件里还没有存下的部分。
func (s *Service) fetch(ctx context.Context, orbID, threadID string, f apigen.OrbKeepFile, old *db.KeptFile) (change, error) {
	q := url.Values{"thread": {threadID}, "path": {f.Path}}
	if old != nil && old.Size > 0 && f.Size >= old.Size {
		q.Set("from", strconv.FormatInt(old.Size, 10))
		q.Set("sum", old.Sha256)
	}
	resp, err := s.o.KeepCall(ctx, orbID, "/keep/file?"+q.Encode(), nil)
	if err != nil {
		var oe *orbs.OrbdError
		if errors.As(err, &oe) && oe.Status == http.StatusNotFound {
			return change{row: db.UpsertKeptFileParams{ThreadID: threadID, Path: f.Path}, gone: true}, nil // 列出之后删掉了
		}
		return change{}, err
	}
	defer resp.Body.Close()
	from, err1 := strconv.ParseInt(resp.Header.Get(orbs.KeepFromHeader), 10, 64)
	size, err2 := strconv.ParseInt(resp.Header.Get(orbs.KeepSizeHeader), 10, 64)
	sum := resp.Header.Get(orbs.KeepSumHeader)
	if err1 != nil || err2 != nil || from > size {
		return change{}, errors.New("unexpected reply")
	}
	// 清单里的修改时间早于这次读取：列出之后又写过的，下一轮按大小或时间不同再取
	c := change{row: db.UpsertKeptFileParams{ThreadID: threadID, Path: f.Path, Size: size, MtimeMs: f.MtimeMs, Sha256: sum, UpdatedAt: s.cfg.Now().UnixMilli()}}
	if old != nil && old.Size == size && old.Sha256 == sum {
		c.keep, c.row.UpdatedAt = old, old.UpdatedAt
		return c, nil
	}
	if size == from {
		return c, nil // 空文件
	}
	h := sha256.New()
	if from > 0 {
		// 整份的校验值也要自己算：只核对新增的一段，等于把环境报的值当真，别的线程会按它来共用
		if err := s.copyKept(ctx, h, *old); err != nil {
			if !lost(err) {
				return change{}, err
			}
			return s.fetch(ctx, orbID, threadID, f, nil) // 已存的那段坏了：整份重新取
		}
		c.keep = old
	}
	if from == 0 {
		same, err := s.findSame(ctx, sum, size)
		if err != nil {
			return change{}, err
		}
		if same != nil {
			// 正文本来就在应答里，读完自己算过才共用：校验值是环境报的，它可以报出别的线程的文件
			if n, err := io.Copy(h, resp.Body); err != nil {
				return change{}, err
			} else if n != size || hex.EncodeToString(h.Sum(nil)) != sum {
				return change{}, errChanged
			}
			c.from = same
			return c, nil
		}
	}
	if err := s.room(ctx, size-from); err != nil {
		return change{}, err
	}
	c.blob, err = s.blobs.put(io.TeeReader(resp.Body, h))
	if err == nil && (c.blob.size != size-from || hex.EncodeToString(h.Sum(nil)) != sum) {
		err = errChanged
	}
	if err != nil {
		s.blobs.drop(c.blob)
		return change{}, err
	}
	return c, nil
}

var errChanged = errors.New("changed while it was read")

// findSame 找一份内容相同、读得出来的留存；没有时返回 nil。
func (s *Service) findSame(ctx context.Context, sum string, size int64) (*db.KeptFile, error) {
	same, err := s.st.Reader().FindKeptFile(ctx, db.FindKeptFileParams{Sha256: sum, Size: size})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	switch err := s.verify(ctx, same); {
	case err == nil:
		return &same, nil
	case lost(err):
		return nil, nil
	default:
		return nil, err
	}
}

// room 确认写下 n 字节后数据盘仍有留空、全部留存也没超过总量：数据库也在这块盘上，写满会让控制面停摆。
func (s *Service) room(ctx context.Context, n int64) error {
	if s.cfg.DiskFree != nil {
		free, err := s.cfg.DiskFree()
		if err != nil {
			return err
		}
		if free-n < s.cfg.MinFree() {
			return errDiskFull
		}
	}
	if s.cfg.DiskSize != nil {
		total, err := s.cfg.DiskSize()
		if err != nil {
			return err
		}
		used, err := s.st.Reader().SumKeptBlobs(ctx)
		if err != nil {
			return err
		}
		if used+n > total/diskShare {
			return errQuota
		}
	}
	return nil
}

// errMoved 表示取文件与提交之间，要共用或接续的那份留存变了：这一轮不提交，下一轮重新取。
var errMoved = errors.New("kept copy changed before it was saved")

// commit 在一个事务里提交一批改动。同一批里一个文件的旧内容可能正是另一个的新内容（互换、改名），而块在失去最后一个引用时就
// 被删掉：先按提交前的样子核对并记下要共用的块，再全部接上新的，最后才去掉旧的。
func (s *Service) commit(ctx context.Context, list []change) error {
	return s.st.Tx(ctx, func(q *db.Queries) error {
		same := func(f *db.KeptFile) error {
			now, err := q.GetKeptFile(ctx, db.GetKeptFileParams{ThreadID: f.ThreadID, Path: f.Path})
			if errors.Is(err, sql.ErrNoRows) || err == nil && (now.Sha256 != f.Sha256 || now.Size != f.Size) {
				return errMoved
			}
			return err
		}
		shared := make([][]db.ListKeptFilePartsRow, len(list))
		first := make([]int64, len(list)) // 新的块从第几段接起
		for i, c := range list {
			var err error
			if c.keep != nil {
				if err = same(c.keep); err != nil {
					return err
				}
			}
			if c.from != nil {
				if err = same(c.from); err != nil {
					return err
				}
				if shared[i], err = q.ListKeptFileParts(ctx, db.ListKeptFilePartsParams{ThreadID: c.from.ThreadID, Path: c.from.Path}); err != nil {
					return err
				}
			}
			if first[i], err = q.NextKeptFilePart(ctx, db.NextKeptFilePartParams{ThreadID: c.row.ThreadID, Path: c.row.Path}); err != nil {
				return err
			}
		}
		for i, c := range list {
			if c.gone {
				continue
			}
			if err := q.UpsertKeptFile(ctx, c.row); err != nil {
				return err
			}
			add := func(blobID string) error {
				return q.AppendKeptFilePart(ctx, db.AppendKeptFilePartParams{ThreadID: c.row.ThreadID, Path: c.row.Path, BlobID: blobID})
			}
			for _, p := range shared[i] {
				if err := add(p.ID); err != nil {
					return err
				}
			}
			if c.blob.id != "" {
				if err := c.blob.insert(ctx, q); err != nil {
					return err
				}
				if err := add(c.blob.id); err != nil {
					return err
				}
			}
		}
		for i, c := range list {
			var err error
			switch {
			case c.gone:
				err = q.DeleteKeptFile(ctx, db.DeleteKeptFileParams{ThreadID: c.row.ThreadID, Path: c.row.Path})
			case c.keep == nil:
				err = q.DeleteKeptFilePartsBefore(ctx, db.DeleteKeptFilePartsBeforeParams{ThreadID: c.row.ThreadID, Path: c.row.Path, Before: first[i]})
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// Open 返回一份留存的文件；没有时返回 ErrNotFound。
func (s *Service) Open(ctx context.Context, threadID, path string) (db.KeptFile, io.ReadCloser, error) {
	f, err := s.st.Reader().GetKeptFile(ctx, db.GetKeptFileParams{ThreadID: threadID, Path: path})
	if errors.Is(err, sql.ErrNoRows) {
		return f, nil, ErrNotFound
	}
	if err != nil {
		return f, nil, err
	}
	// 先整个核对一遍再给：读到一半才发现损坏的话，前半已经发出去了
	if err := s.verify(ctx, f); lost(err) {
		return f, nil, ErrMissing
	} else if err != nil {
		return f, nil, err
	}
	r, err := s.read(ctx, f)
	return f, r, err
}

// copyKept 把一份留存的原文写进 w，并核对长度。
func (s *Service) copyKept(ctx context.Context, w io.Writer, f db.KeptFile) error {
	r, err := s.read(ctx, f)
	if err != nil {
		return err
	}
	defer r.Close()
	n, err := io.Copy(w, r)
	if err == nil && n != f.Size {
		err = errDamaged
	}
	return err
}

// verify 读完一份留存、核对校验值，并把读不读得出来记在登记上（页面据此列出）。
func (s *Service) verify(ctx context.Context, f db.KeptFile) error {
	h := sha256.New()
	err := s.copyKept(ctx, h, f)
	if err == nil && hex.EncodeToString(h.Sum(nil)) != f.Sha256 {
		err = errDamaged
	}
	switch {
	case err == nil && f.Broken:
		return s.setBroken(ctx, f, false)
	case lost(err) && !f.Broken:
		slog.Warn("keep: 留存的内容读不出来", "thread", f.ThreadID, "path", f.Path, "err", err)
		return errors.Join(err, s.setBroken(ctx, f, true))
	}
	return err
}

func (s *Service) setBroken(ctx context.Context, f db.KeptFile, broken bool) error {
	return s.st.Q.SetKeptFileBroken(ctx, db.SetKeptFileBrokenParams{Broken: broken, ThreadID: f.ThreadID, Path: f.Path, Sha256: f.Sha256})
}

// missing 列出线程里登记还在、内容却读不出来的留存：文件不在了，或读的时候发现损坏。
func (s *Service) missing(ctx context.Context, threadID string) (map[string]bool, error) {
	parts, err := s.st.Reader().ListKeptFileBlobsOnDisk(ctx, threadID)
	if err != nil {
		return nil, err
	}
	broken, err := s.st.Reader().ListBrokenKeptFiles(ctx, threadID)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range broken {
		out[p] = true
	}
	for _, p := range parts {
		if out[p.Path] {
			continue
		}
		gone, err := s.blobs.gone(p.BlobID)
		if err != nil {
			return nil, err
		}
		if gone {
			out[p.Path] = true
		}
	}
	return out, nil
}

func (s *Service) read(ctx context.Context, f db.KeptFile) (io.ReadCloser, error) {
	parts, err := s.st.Reader().ListKeptFileParts(ctx, db.ListKeptFilePartsParams{ThreadID: f.ThreadID, Path: f.Path})
	if err != nil {
		return nil, err
	}
	pr := &partsReader{ctx: ctx, b: s.blobs}
	for _, p := range parts {
		pr.parts = append(pr.parts, p.ID)
	}
	return pr, nil
}

// Each 依次给出一个线程留存的全部文件（写回新环境）。读不出来的不给 fn，记在登记上，路径放进 skipped；其余照样写回。
func (s *Service) Each(ctx context.Context, threadID string, fn func(path string, size int64, mtime time.Time, r io.Reader) error) (skipped []string, err error) {
	rows, err := s.st.Reader().ListKeptFiles(ctx, threadID)
	if err != nil {
		return nil, err
	}
	for _, f := range rows {
		if err := s.verify(ctx, f); lost(err) {
			if err := s.st.Q.SetKeptFileNotRestored(ctx, db.SetKeptFileNotRestoredParams{ThreadID: f.ThreadID, Path: f.Path, Sha256: f.Sha256}); err != nil {
				return nil, err
			}
			skipped = append(skipped, f.Path)
			continue
		} else if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		r, err := s.read(ctx, f)
		if err != nil {
			return nil, err
		}
		err = fn(f.Path, f.Size, time.UnixMilli(f.MtimeMs), r)
		_ = r.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
	}
	return skipped, nil
}

// Status 是线程附属文件的留存情况。
func (s *Service) Status(ctx context.Context, threadID string) (apigen.SessionFiles, error) {
	var out apigen.SessionFiles
	sum, err := s.st.Reader().SumKeptFiles(ctx, threadID)
	if err != nil {
		return out, err
	}
	out.Files, out.Bytes = int(sum.Files), sum.Bytes
	missing, err := s.missing(ctx, threadID)
	if err != nil {
		return out, err
	}
	if len(missing) > 0 {
		paths := slices.Sorted(maps.Keys(missing))
		out.Missing, out.MissingPaths = new(len(paths)), paths
	}
	row, err := s.st.Reader().GetKeptPending(ctx, threadID)
	switch {
	case err == nil:
		out.Pending = new(apigen.SessionFilesPending(row.Reason))
	case !errors.Is(err, sql.ErrNoRows):
		return out, err
	default:
		s.mu.Lock()
		if j := s.jobs[threadID]; j != nil && (j.dirty || j.running) {
			out.Pending = new(apigen.SessionFilesPending(pendingSaving))
		}
		s.mu.Unlock()
	}
	return out, nil
}

// UpToDate 报告线程最近一轮的附属文件是不是都存好了。
func (s *Service) UpToDate(ctx context.Context, threadID string) (bool, error) {
	_, err := s.st.Reader().GetKeptPending(ctx, threadID)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[threadID]
	return j == nil || !j.dirty && !j.running, nil
}

// Btw 是线程主会话留存的旁问记录：agent 不在时代替 Core 的 get_btw_history，格式与它相同。
func (s *Service) Btw(ctx context.Context, threadID string) ([]map[string]any, error) {
	rows, err := s.st.Reader().ListKeptFiles(ctx, threadID)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, f := range rows {
		// <会话>/btw-history/entry-<id>.json；sessions/ 下是子 agent 各自的
		p := strings.Split(f.Path, "/")
		if len(p) != 3 || p[1] != "btw-history" || !strings.HasPrefix(p[2], "entry-") || !strings.HasSuffix(p[2], ".json") {
			continue
		}
		if err := s.verify(ctx, f); lost(err) {
			continue // 页面在「对话引用的文件」里列出它
		} else if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		var raw bytes.Buffer
		if err := s.copyKept(ctx, &raw, f); err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		var rec map[string]any
		if err := json.Unmarshal(raw.Bytes(), &rec); err != nil {
			// 存下时就不是完整的 JSON（agent 写到一半环境没了）：与 Core 一样跳过这一条
			slog.Warn("keep: 旁问记录不完整", "thread", threadID, "path", f.Path, "err", err)
			continue
		}
		interrupt(rec)
		if turns, ok := rec["followUps"].([]any); ok {
			for _, t := range turns {
				if m, ok := t.(map[string]any); ok {
					interrupt(m)
				}
			}
		}
		out = append(out, rec)
	}
	return out, nil
}

// interrupt 把没答完就断了的一轮标成中断（同 Core 重新打开历史时的处理）。
func interrupt(turn map[string]any) {
	if turn["status"] == "running" {
		turn["status"] = "interrupted"
	}
}

// ---- 线程事件 ----

// StateChanged 在一轮结束（离开 working）时触发同步。
func (s *Service) StateChanged(ev threads.StateEvent) {
	if ev.Prev == threads.StateWorking && ev.State != threads.StateWorking {
		s.Mark(ev.ThreadID)
	}
}

// SideFilesChanged 在回合之外写了附属文件（旁问）时触发同步。
func (s *Service) SideFilesChanged(threadID string) { s.Mark(threadID) }

func (*Service) InputRequested(threads.InputEvent) {}
func (*Service) InputResolved(string, string)      {}
func (*Service) Seen(string)                       {}
func (*Service) TurnEnded(threads.TurnEvent)       {}
func (*Service) EntriesAppended(string)            {}
