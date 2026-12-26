package notify

// SetReviews 接上「做完换人查」：holding 为真的线程做完时先不发完成通知，查过了由 ReviewDone 发；要主人定的事走线程的待答请求。
// 须在服务对外可用之前调用。
func (s *Service) SetReviews(holding func(threadID string) bool) { s.reviewing = holding }

// ReviewDone 发出做完时压下的完成通知。
func (s *Service) ReviewDone(threadID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Watching(threadID) {
		return
	}
	pt := &pendingTimer{gen: s.threadGen[threadID], titleGen: s.titleGen[threadID]}
	s.armLocked(threadID, timerKey{kind: KindDone}, s.cfg.DoneDelay, pt)
	s.startSummaryLocked(threadID, pt)
}
