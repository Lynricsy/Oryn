package notify

import (
	"time"

	"github.com/Lynricsy/Oryn/internal/threads"
)

// Watching 报告是否有人正在看该线程。和通知决策共用时钟、空闲阈值及旧客户端兼容规则。
func (s *Service) Watching(threadID string) bool {
	return s.cfg.Presence.Watch(threadID, s.cfg.Now(), s.cfg.PresenceIdle).Active
}

// 变化回调只负责唤醒。不同连接的回调可能交错，持通知锁后再读取最新状态。
func (s *Service) presenceChanged(threadID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.timers[threadID]) == 0 && !s.owed[threadID] && !s.held[threadID] {
		return
	}
	s.reconsiderLocked(threadID, false)
}

func (s *Service) reconsiderLocked(threadID string, seen bool) {
	now := s.cfg.Now()
	w := s.cfg.Presence.Watch(threadID, now, s.cfg.PresenceIdle)
	if seen || w.Active {
		delete(s.owed, threadID)
		delete(s.held, threadID)
		s.cancelLocked(threadID, timerKey{kind: KindDone})
		s.cancelLocked(threadID, timerKey{kind: KindError})
	}
	for key, pt := range s.timers[threadID] {
		if key.kind != KindInput || (pt.watch == w && (!seen || w.Active)) {
			continue
		}
		// 换指针让已入队的旧回调失效；帧只读，不重复复制。
		next := *pt
		s.scheduleInputLocked(threadID, key, &next, now, w)
	}
}

// 有人在看不排推送，只在活跃信号到期时复查（浏览器可能已冻结，收不到离开帧）。
// 仅手机在看时另有从首次请求算起的硬期限，续报不能把它往后挪。
func (s *Service) scheduleInputLocked(threadID string, key timerKey, pt *pendingTimer, now time.Time, w threads.Watch) {
	pt.watch = w
	d := s.cfg.InputDelay
	if pt.inTurn {
		d = pt.since.Add(questionTurnWait).Sub(now)
	}
	if w.Active {
		d = w.Until.Sub(now)
		if w.MobileOnly {
			d = min(d, pt.since.Add(s.cfg.MobileForegroundGrace).Sub(now))
		}
	}
	s.armLocked(threadID, key, max(0, d), pt)
}

// readyLocked 在出队时复核在场状态，包括已触发但尚未处理的定时器。
func (s *Service) readyLocked(ev event) bool {
	now := s.cfg.Now()
	w := s.cfg.Presence.Watch(ev.threadID, now, s.cfg.PresenceIdle)
	if ev.key.kind != KindInput {
		if w.Active {
			s.cancelLocked(ev.threadID, ev.key)
		}
		return !w.Active
	}
	pt := ev.timer
	if (!w.Active && !pt.watch.Active) || (w.MobileOnly && now.Sub(pt.since) >= s.cfg.MobileForegroundGrace) {
		return true
	}
	next := *pt
	s.scheduleInputLocked(ev.threadID, ev.key, &next, now, w)
	return false
}
