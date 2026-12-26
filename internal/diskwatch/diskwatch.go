// Package diskwatch 看控制面数据目录所在的盘还剩多少，快满时给出提醒（收件箱与「设置 → 回收与存储」）。
// 每分钟一次 statfs，不扫目录；只提醒，不限制使用。
package diskwatch

import (
	"context"
	"log/slog"
	"sync"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	every = time.Minute
	// 剩余不足 lowPercent 或 lowBytes 时提醒；两项都回到恢复线以上才撤下，在阈值附近来回时不反复提醒。
	lowPercent   = 5
	lowBytes     = 1 << 30
	clearPercent = 7
	clearBytes   = 3 << 29 // 1.5 GiB
)

// Watcher 是一块盘的提醒状态。
type Watcher struct {
	dir     string
	statfs  func(dir string) (free, total int64, err error)
	changed func()

	mu  sync.Mutex
	low *apigen.DiskLow
}

// New 看 dir 所在的盘；changed 在提醒出现或撤下时调用。
func New(dir string, changed func()) *Watcher {
	return &Watcher{dir: dir, statfs: statfs, changed: changed}
}

// statfs 返回 dir 所在文件系统的可用（非特权用户）与总字节数。
func statfs(dir string) (free, total int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), int64(st.Blocks) * int64(st.Bsize), nil
}

// Run 定时检查，直到 ctx 结束。
func (w *Watcher) Run(ctx context.Context) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		w.check()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (w *Watcher) check() {
	free, total, err := w.statfs(w.dir)
	if err != nil {
		slog.Warn("diskwatch: 读取数据盘可用空间失败", "dir", w.dir, "err", err)
		return
	}
	w.mu.Lock()
	was := w.low != nil
	percent, bytes := int64(lowPercent), int64(lowBytes)
	if was {
		percent, bytes = clearPercent, clearBytes
	}
	low := free < bytes || free < total/100*percent
	w.low = nil
	if low {
		w.low = &apigen.DiskLow{FreeBytes: free, TotalBytes: total}
	}
	w.mu.Unlock()
	if low == was {
		return
	}
	slog.Warn("diskwatch: 数据盘空间提醒变化", "low", low, "free", free, "total", total)
	w.changed()
}

// Low 返回当前的提醒；空间够时为 nil。
func (w *Watcher) Low() *apigen.DiskLow {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.low
}
