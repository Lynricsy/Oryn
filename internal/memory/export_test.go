package memory

// NoOldBatches 当作已确认没有旧的多条任务：没有 Hindsight 可问的中转用例使用。
func (s *Service) NoOldBatches() { s.noBatches.Store(true) }
