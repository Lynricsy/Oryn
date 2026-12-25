package keep

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/orbs"
)

// 还没存好的原因（SessionFiles.pending、KeptCode.pending）。
const (
	pendingSaving      = "saving"
	pendingUnreachable = "unreachable"
	pendingOutdated    = "outdated"
	pendingDiskFull    = "disk_full"
	pendingQuota       = "quota"
	pendingFailed      = "failed"
)

var (
	errDiskFull = errors.New("keep: the data disk is below its free space floor")
	errQuota    = errors.New("keep: kept content reached its share of the data disk")
)

// queue 按键（线程或 orb）合并同步请求：同一个键同时只跑一次，跑的途中又有变化就再跑一遍，失败后自己重试。
type queue struct {
	what string
	// sync 同步一个键；report 记下结果，reason 为空表示存好了。
	sync   func(ctx context.Context, key string) error
	report func(ctx context.Context, key, reason string) error

	settle, retryMin, retryMax time.Duration
	sem                        chan struct{}

	mu     sync.Mutex
	ctx    context.Context // start 之前为 nil：只记下有变化的键
	jobs   map[string]*job
	wg     sync.WaitGroup
	closed bool
}

type job struct {
	dirty, running bool
	fails          int
	retry          *time.Timer
}

func (q *queue) start(ctx context.Context) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.ctx = ctx
	for key, j := range q.jobs {
		if j.dirty {
			q.startLocked(key, j)
		}
	}
}

// stop 等正在跑的同步随 ctx 结束。
func (q *queue) stop() {
	q.mu.Lock()
	q.closed = true
	for _, j := range q.jobs {
		if j.retry != nil {
			j.retry.Stop()
		}
	}
	q.mu.Unlock()
	q.wg.Wait()
}

// mark 记下 key 可能有变化，稍后同步。可在持有线程锁时调用。
func (q *queue) mark(key string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	j := q.jobs[key]
	if j == nil {
		j = &job{}
		q.jobs[key] = j
	}
	j.dirty = true
	if q.ctx != nil {
		q.startLocked(key, j)
	}
}

// busy 报告 key 正在同步或等着同步。
func (q *queue) busy(key string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	j := q.jobs[key]
	return j != nil && (j.dirty || j.running)
}

func (q *queue) startLocked(key string, j *job) {
	if j.running {
		return
	}
	if j.retry != nil {
		j.retry.Stop()
		j.retry = nil
	}
	j.running = true
	ctx := q.ctx
	q.wg.Go(func() {
		for q.once(ctx, key, j) {
		}
	})
}

// once 同步一次；期间又有变化时返回 true。
func (q *queue) once(ctx context.Context, key string, j *job) (again bool) {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(q.settle):
	}
	select {
	case <-ctx.Done():
		return false
	case q.sem <- struct{}{}:
	}
	q.mu.Lock()
	j.dirty = false
	q.mu.Unlock()
	err := q.sync(ctx, key)
	<-q.sem
	if ctx.Err() != nil {
		return false
	}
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
		slog.Warn("keep: 留存失败，稍后重试", "what", q.what, "key", key, "err", err)
	}
	q.mu.Lock()
	again = j.dirty
	if !again {
		j.running = false // 先放开再推送：客户端收到推送后来取，看到的不能还是「正在保存」
	}
	q.mu.Unlock()
	if err := q.report(ctx, key, reason); err != nil && ctx.Err() == nil {
		slog.Warn("keep: 记录留存状态失败", "what", q.what, "key", key, "err", err)
	}
	if again {
		return true
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	switch reason {
	case "":
		j.fails = 0
	case pendingOutdated, pendingUnreachable: // 连上（或换了新 orbd）时 link_up 会再触发
	default:
		if j.running || q.closed {
			break
		}
		wait := min(q.retryMin<<min(j.fails, 16), q.retryMax)
		j.fails++
		j.retry = time.AfterFunc(wait, func() { q.mark(key) })
	}
	return false
}
