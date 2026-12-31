package threads

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/videoposter"
)

// 会话图片 blob 的回收（C7）。
//
// 引用：转录条目里的 `blob:sha256:<hex>` 在入库事务里登记到 blob_refs（按线程）；线程删除经外键级联删掉引用。
// 最后一条引用消失时由触发器记下 blobs.unref_at（迁移 0082），重新被引用时清掉。
// 回收：unref_at 早于宽限期的 blob 分批删除行与文件；删行语句复核「仍无引用」，与并发入库不冲突。
// 回填：迁移之前的条目没有登记引用。启动后按条目主键分批解析补登，进度落库；回填完成之前不删除任何 blob。
// 扫尾：先 Rename 后登记失败的文件、崩溃残留的临时文件没有行，按天分批扫目录清掉。

const (
	// blobGrace 是 blob 不再被引用之后保留的时长。
	blobGrace = 24 * time.Hour
	// blobGCInterval 是回收的周期。
	blobGCInterval = 30 * time.Minute
	// blobGCBatch / blobGCMaxBatches：一批删除的 blob 数与一轮的批数上限（积压由后续几轮消化）。
	blobGCBatch      = 200
	blobGCMaxBatches = 10
	// blobBackfillBatch 是回填一页读的条目数。
	blobBackfillBatch = 500
	// blobSweepEvery 是扫目录清理未登记文件的周期；blobSweepBatch 是一次 Readdirnames 的条目数。
	blobSweepEvery = 24 * time.Hour
	blobSweepBatch = 256
	// blobTmpPrefix 是接收中的临时文件前缀；超过 blobTmpStale 的视为崩溃残留。
	blobTmpPrefix = videoposter.TempPrefix
	blobTmpStale  = time.Hour
	// maxBlobInflightBytes 是同时接收中的 blob 字节预算；blobBudgetWait 是等额度的上限。
	maxBlobInflightBytes = 2 << 30
	blobBudgetWait       = 2 * time.Minute
)

// runBlobGC 是 blob 回收循环：先回填引用，完成后每轮回收过了宽限期的 blob，并按天扫一次目录。
func (s *Service) runBlobGC(ctx context.Context) {
	t := time.NewTicker(blobGCInterval)
	defer t.Stop()
	var lastSweep time.Time
	for {
		done, err := s.backfillBlobRefs(ctx)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				slog.Warn("threads: 回填 blob 引用失败，下轮继续", "err", err)
			}
		case done:
			if n, err := s.collectBlobs(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("threads: 回收 blob 失败", "err", err)
			} else if n > 0 {
				slog.Info("threads: 已回收不再被引用的 blob", "count", n)
			}
			if time.Since(lastSweep) >= blobSweepEvery {
				lastSweep = time.Now()
				if n, err := s.sweepBlobFiles(ctx); err != nil && ctx.Err() == nil {
					slog.Warn("threads: 清理未登记的 blob 文件失败", "err", err)
				} else if n > 0 {
					slog.Info("threads: 已清理未登记的 blob 文件", "count", n)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// backfillBlobRefs 从已有条目补登 blob 引用（可中断、可续作）；返回是否已完成。完成前给从未被引用的旧 blob 起算
// 宽限期（触发器只管之后的增减）。
func (s *Service) backfillBlobRefs(ctx context.Context) (bool, error) {
	st, err := s.st.Q.GetBlobGCState(ctx)
	if err != nil {
		return false, err
	}
	if st.BackfillDone {
		return true, nil
	}
	// 游标 (thread, seq)：线程内按 seq 分页，读完再跳到下一个线程；每一页都是主键上的定位查找。
	thread, seq := st.BackfillThread, st.BackfillSeq
	if thread == "" {
		if thread, err = s.nextBackfillThread(ctx, ""); err != nil {
			return false, err
		}
	}
	for thread != "" {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		rows, err := s.st.Q.ListEntryBlobPayloads(ctx, db.ListEntryBlobPayloadsParams{ThreadID: thread, AfterSeq: seq, Lim: blobBackfillBatch})
		if err != nil {
			return false, err
		}
		if len(rows) > 0 {
			last := rows[len(rows)-1].Seq
			err = s.st.Tx(ctx, func(q *db.Queries) error {
				for _, r := range rows {
					if len(r.Payload) == 0 {
						continue
					}
					seen := map[string]bool{}
					for _, m := range blobRefRe.FindAllSubmatch(r.Payload, -1) {
						sha := string(m[1])
						if seen[sha] {
							continue
						}
						seen[sha] = true
						if err := q.InsertBlobRef(ctx, db.InsertBlobRefParams{Sha256: sha, ThreadID: thread}); err != nil {
							return err
						}
					}
				}
				return q.SetBlobGCState(ctx, db.SetBlobGCStateParams{BackfillThread: thread, BackfillSeq: last})
			})
			if err != nil {
				return false, err
			}
			seq = last
		}
		if len(rows) < blobBackfillBatch {
			if thread, err = s.nextBackfillThread(ctx, thread); err != nil {
				return false, err
			}
			seq = 0
		}
	}
	now := s.now()
	after := ""
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		shas, err := s.st.Q.ListBlobSHAsAfter(ctx, db.ListBlobSHAsAfterParams{After: after, Lim: blobBackfillBatch})
		if err != nil {
			return false, err
		}
		if len(shas) == 0 {
			break
		}
		err = s.st.Tx(ctx, func(q *db.Queries) error {
			for _, sha := range shas {
				if err := q.MarkBlobUnrefIfOrphan(ctx, db.MarkBlobUnrefIfOrphanParams{Now: &now, Sha: sha}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return false, err
		}
		after = shas[len(shas)-1]
		if len(shas) < blobBackfillBatch {
			break
		}
	}
	if err := s.st.Q.SetBlobGCState(ctx, db.SetBlobGCStateParams{BackfillDone: true}); err != nil {
		return false, err
	}
	slog.Info("threads: blob 引用回填完成")
	return true, nil
}

// nextBackfillThread 返回 id 大于 after 的下一个有条目的线程；没有了返回空串。
func (s *Service) nextBackfillThread(ctx context.Context, after string) (string, error) {
	id, err := s.st.Q.NextEntryThread(ctx, after)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// collectBlobs 分批删除不再被引用超过 blobGrace 的 blob（行与文件）；返回删除数。
func (s *Service) collectBlobs(ctx context.Context) (int, error) {
	before := s.now() - blobGrace.Milliseconds()
	total := 0
	for range blobGCMaxBatches {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		shas, err := s.st.Q.ListExpiredBlobs(ctx, db.ListExpiredBlobsParams{Before: &before, Lim: blobGCBatch})
		if err != nil {
			return total, err
		}
		for _, sha := range shas {
			ok, err := s.deleteBlob(ctx, sha, before)
			if err != nil {
				return total, err
			}
			if ok {
				total++
			}
		}
		if len(shas) < blobGCBatch {
			break
		}
	}
	return total, nil
}

// deleteBlob 在 blob 仍无引用且过了宽限期时删行、再删文件；返回是否删除。文件删除失败时行已不在，
// 留下的文件由 sweepBlobFiles 清理。
func (s *Service) deleteBlob(ctx context.Context, sha string, before int64) (bool, error) {
	s.blobMu.Lock()
	defer s.blobMu.Unlock()
	n, err := s.st.Q.DeleteExpiredBlob(ctx, db.DeleteExpiredBlobParams{Sha: sha, Before: &before})
	if err != nil || n == 0 {
		return false, err
	}
	if err := os.Remove(s.BlobPath(sha)); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("threads: 删除 blob 文件失败，留待目录清理", "sha256", sha, "err", err)
	}
	videoposter.Remove(s.BlobPath(sha))
	return true, nil
}

// sweepBlobFiles 分批扫 <DataDir>/blobs，删除没有行的 blob 文件与过期的临时文件；返回删除数。
func (s *Service) sweepBlobFiles(ctx context.Context) (int, error) {
	root := filepath.Join(s.cfg.DataDir, "blobs")
	total := 0
	err := readDirBatched(ctx, root, func(sub string) error {
		if len(sub) != 2 {
			return nil
		}
		dir := filepath.Join(root, sub)
		return readDirBatched(ctx, dir, func(name string) error {
			path := filepath.Join(dir, name)
			if strings.HasPrefix(name, blobTmpPrefix) {
				if fi, err := os.Lstat(path); err == nil && time.Since(fi.ModTime()) > blobTmpStale {
					if os.Remove(path) == nil {
						total++
					}
				}
				return nil
			}
			name = strings.TrimSuffix(name, videoposter.Suffix)
			if len(name) != 64 || !strings.HasPrefix(name, sub) {
				return nil
			}
			// 与 storeBlob 的「发布文件 + 登记行」互斥：持锁复核仍没有行才删
			s.blobMu.Lock()
			defer s.blobMu.Unlock()
			if _, err := s.st.Q.GetBlob(ctx, name); !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if os.Remove(path) == nil {
				total++
			}
			return nil
		})
	})
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return total, err
}

// readDirBatched 按固定批次读目录项名（不一次性读入超宽目录），逐批检查 ctx。
func readDirBatched(ctx context.Context, dir string, fn func(name string) error) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		names, err := d.Readdirnames(blobSweepBatch)
		for _, n := range names {
			if ferr := fn(n); ferr != nil {
				return ferr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// byteBudget 是可取消等待的字节额度。单次请求超过上限时只在额度全空时放行（单个 blob 本身另有上限）。
type byteBudget struct {
	mu      sync.Mutex
	used    int64
	limit   int64
	changed chan struct{}
}

func newByteBudget(limit int64) *byteBudget {
	return &byteBudget{limit: limit, changed: make(chan struct{})}
}

func (b *byteBudget) acquire(ctx context.Context, n int64) error {
	for {
		b.mu.Lock()
		if b.used == 0 || b.used+n <= b.limit {
			b.used += n
			b.mu.Unlock()
			return nil
		}
		ch := b.changed
		b.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (b *byteBudget) release(n int64) {
	b.mu.Lock()
	b.used -= n
	close(b.changed)
	b.changed = make(chan struct{})
	b.mu.Unlock()
}
