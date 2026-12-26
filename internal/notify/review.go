package notify

import (
	"encoding/json"

	"github.com/Lynricsy/Oryn/internal/threads"
)

// ReviewRequestID 是「做完换人查」等主人定的那条通知的请求 id：一条线程同时至多一件。
const ReviewRequestID = "review"

// SetReviews 接上「做完换人查」：holding 为真的线程做完时先不发完成通知，查过了由 ReviewDone 发。须在服务对外可用之前调用。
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

// ReviewAsked 登记一件要主人定的事，规则同待答提问；ReviewAnswered 撤掉它。
func (s *Service) ReviewAsked(threadID, title string) {
	frame, _ := json.Marshal(map[string]string{"type": "extension_ui_request", "id": ReviewRequestID, "method": ReviewRequestID, "title": title})
	s.InputRequested(threads.InputEvent{ThreadID: threadID, RequestID: ReviewRequestID, Frame: frame})
}

func (s *Service) ReviewAnswered(threadID string) { s.InputResolved(threadID, ReviewRequestID) }
