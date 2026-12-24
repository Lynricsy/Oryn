package threads

import (
	"context"
	"time"
)

// 供外部测试包（threads_test，用 threadstest harness）使用的内部入口。

func init() {
	// 测试里等静止与等目标 orb 就绪不必按生产的秒级间隔轮询
	swapQuiescePoll = 20 * time.Millisecond
	swapPoll = 20 * time.Millisecond
}

// RetainSweepForTest 立即执行一次旧 orb 保留期回收（生产由 retainLoop 每 30 秒执行）。
func (s *Service) RetainSweepForTest(ctx context.Context) { s.retainSweep(ctx) }

// BlockQuiesceForTest 让线程不静止（on）或恢复（off），使热换停在等待静止阶段：借用只挡冻结闸门的 cfgSyncs 计数
// （回写中央配置在途），它不影响线程状态，也不会被 agent 的状态同步清掉。
func (s *Service) BlockQuiesceForTest(ctx context.Context, threadID string, on bool) error {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return err
	}
	t.mu.Lock()
	if on {
		t.cfgSyncs++
	} else {
		t.cfgSyncs--
	}
	t.mu.Unlock()
	return nil
}

// HoldResizeForTest 让已批准的申请停在「还没交给 provider」，返回放行函数。
func (s *Service) HoldResizeForTest(id string) (release func()) {
	s.resizing.Store(id, struct{}{})
	return func() {
		s.resizing.Delete(id)
		s.go_(func(ctx context.Context) { s.applyResize(ctx, id) })
	}
}

// OnSwapWaitsResizeForTest 在热换因为配置调整没做完而停下等待时调用 fn（每轮检查一次）；StartSwaps 之前设置。
func (s *Service) OnSwapWaitsResizeForTest(fn func(orbID string)) { s.swapWaitsResize = fn }

// NopSink 是丢弃全部事件的 Sink，外部测试包嵌入它只记录关心的事件。
type NopSink = nopSink
