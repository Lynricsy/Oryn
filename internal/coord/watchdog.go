package coord

import (
	"context"
	"log/slog"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 看门狗（M40 S7，D3）：助手对话 working 却长时间没有任何进展——watchdogStall 内没有 agent 帧、没有在途宿主工具调用、
// Core 也没有未完成的异步工作——就中止这一回合，回到空闲后投一条说明。否则主线卡在 working 时，后续自动来料全部
// 排在 followUp 后面出不来。同一对话 watchdogCooldown 内至多处置一次；每次处置写操作记录（abort_thread，自动来源）。

const (
	watchdogStall    = 10 * time.Minute
	watchdogCooldown = 30 * time.Minute
)

// watchdogText 是中止后的说明。
const watchdogText = "[Oryn watchdog · automatic] Your previous turn made no progress for 10 minutes and was stopped. " +
	"Messages that arrived meanwhile are delivered next. If the stopped work still matters, resume it; if it involved an " +
	"external action, check its state first."

// watchdogState 是看门狗的内存状态（s.mu 保护）：last 是各对话上次处置的时间（毫秒），stopped 是已中止、等回到空闲后
// 投说明的对话及要投的说明（看门狗为 watchdogText，守门人熔断为 gateStopText）。
type watchdogState struct {
	last    map[string]int64
	stopped map[string]string
}

// progressFn 返回对话的回合进度（测试可替换）。
func (s *Service) progressFn(threadID string) (threads.Progress, bool) {
	if s.progress != nil {
		return s.progress(threadID)
	}
	return s.th.Progress(threadID)
}

// watchdog 扫一遍 working 的助手对话，中止卡死的（Run 每分钟调用）。
func (s *Service) watchdog(ctx context.Context) {
	rows, err := s.st.Q.ListWorkingAssistantThreads(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("coord: 看门狗读取对话失败", "err", err)
		}
		return
	}
	now := s.nowMs()
	for _, r := range rows {
		p, ok := s.progressFn(r.ID)
		if !ok || !p.Working || p.HostCalls > 0 || p.PendingAsync {
			continue
		}
		// 回合刚开始时还没有帧：从进入 working 的时刻算
		if now-max(p.LastFrameAt, r.StateChangedAt) < watchdogStall.Milliseconds() {
			continue
		}
		s.mu.Lock()
		if s.wdg.last == nil {
			s.wdg.last, s.wdg.stopped = map[string]int64{}, map[string]string{}
		}
		recent := now-s.wdg.last[r.ID] < watchdogCooldown.Milliseconds()
		if !recent {
			s.wdg.last[r.ID] = now
			s.wdg.stopped[r.ID] = watchdogText
		}
		s.mu.Unlock()
		if recent {
			continue
		}
		slog.Warn("coord: 看门狗中止卡住的助手回合", "thread", r.ID, "lastFrameAt", p.LastFrameAt)
		err := s.th.Abort(ctx, r.ID)
		s.audit(ctx, threads.KindAssistant, r.ID, false, string(apigen.ActionAbortThread), r.ID, "",
			"watchdog: no progress for 10 minutes", err)
		if err != nil {
			s.mu.Lock()
			delete(s.wdg.stopped, r.ID)
			s.mu.Unlock()
		}
	}
}

// watchdogOnSettled 在被中止的对话（看门狗、守门人熔断）离开 working 时（StateChanged，持线程锁）投说明：只动内存，
// 投递在别的 goroutine。
func (s *Service) watchdogOnSettled(ev threads.StateEvent) {
	if ev.Prev != threads.StateWorking || ev.State == threads.StateWorking {
		return
	}
	s.mu.Lock()
	text := s.wdg.stopped[ev.ThreadID]
	delete(s.wdg.stopped, ev.ThreadID)
	s.mu.Unlock()
	if text == "" {
		return
	}
	go func() {
		s.markMainAutoTurn(ev.ThreadID)
		if _, err := s.autoDeliverFn(context.Background(), ev.ThreadID, threads.AutoMessage{Text: text, Tag: ids.New("wdg")}, nil); err != nil {
			slog.Warn("coord: 投递看门狗说明失败", "thread", ev.ThreadID, "err", err)
			s.clearMainAutoTurn(ev.ThreadID)
		}
	}()
}
