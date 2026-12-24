package memory

import "time"

// NoOldBatches 当作已确认没有旧的多条任务：没有 Hindsight 可问的中转用例使用。
func (s *Service) NoOldBatches() { s.noBatches.Store(true) }

// SetCutSyncWait 改等条目同步的上限，返回复原函数。
func SetCutSyncWait(d time.Duration) func() {
	old := cutSyncWait
	cutSyncWait = d
	return func() { cutSyncWait = old }
}
