package share

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/semaphore"
)

// 分享服务读条目正文的全局在途字节预算。
//
// 单页已经按字节截断（page 在读正文前按长度准入），但每页的内存要一直留到调用方用完：REST 写完响应、实时回放把这页
// 放进发送队列、`.md` 导出与发布前扫描逐条处理完。并发打开的人一多，按页限字节仍会随并发线性增长；这里给所有读者
// 一个共同的上限，读正文前按将读入的原始字节数申请，用完归还。
const (
	// readBudgetBytes 是全部分享读取同时驻留的正文字节上限。
	readBudgetBytes = 256 << 20
	// readBudgetWait 是一次阻塞申请的最长等待；等不到就返回 errReadBusy（REST 回 503 + Retry-After），不无限排队。
	readBudgetWait = 10 * time.Second
)

// errReadBusy 表示全局读取预算已满。
var errReadBusy = &Error{Status: http.StatusServiceUnavailable, Code: "share_busy", Message: "too many share reads in progress, retry shortly"}

// readBudget 是按字节加权的信号量；nil 表示不限（测试里直接构造的 scope）。
type readBudget struct {
	sem   *semaphore.Weighted
	limit int64
	wait  time.Duration
}

func newReadBudget(limit int64, wait time.Duration) *readBudget {
	return &readBudget{sem: semaphore.NewWeighted(limit), limit: limit, wait: wait}
}

// clamp 把申请量限制在总预算内：单条超过总预算的条目（入库单行上限约 94MiB，总预算 256MiB 时不会出现）独占全部额度后仍可读。
func (b *readBudget) clamp(n int64) int64 {
	return max(1, min(n, b.limit))
}

// acquire 阻塞申请 n 字节，至多等 b.wait（随 ctx 取消）。返回的 release 可重复调用。
func (b *readBudget) acquire(ctx context.Context, n int64) (func(), error) {
	if b == nil {
		return func() {}, nil
	}
	n = b.clamp(n)
	wctx, cancel := context.WithTimeout(ctx, b.wait)
	defer cancel()
	if err := b.sem.Acquire(wctx, n); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errReadBusy
		}
		return nil, err
	}
	return b.releaser(n), nil
}

// tryAcquire 不等待地申请 n 字节。
func (b *readBudget) tryAcquire(n int64) (func(), bool) {
	if b == nil {
		return func() {}, true
	}
	n = b.clamp(n)
	if !b.sem.TryAcquire(n) {
		return nil, false
	}
	return b.releaser(n), true
}

func (b *readBudget) releaser(n int64) func() {
	var once sync.Once
	return func() { once.Do(func() { b.sem.Release(n) }) }
}

// releaseAll 把多次申请合成一个可重复调用的 release。
func releaseAll(fs []func()) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			for _, f := range fs {
				f()
			}
		})
	}
}
