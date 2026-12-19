package ownermem

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// Jobs 返回助手记忆的两条后台作业概况（M55 系统后台作业总览）：写入与主题整理。只读库，不请求 Hindsight（不复用 Status）。
func (s *Service) Jobs(ctx context.Context) ([]apigen.SystemJob, error) {
	st, err := s.loadSettings(ctx)
	if err != nil {
		return nil, err
	}
	// 与 Enabled 同一判定，只是复用已读出的设置行。
	enabled := st.Enabled != 0 && s.Available(ctx)

	retain := apigen.SystemJob{
		ID: "memory.retain", Kind: apigen.SystemJobMemoryRetain, Enabled: enabled,
		EverySeconds: new(int(scanInterval.Seconds())),
	}
	last, err := s.cfg.Q.LatestOwnerMemoryRetain(ctx)
	if err != nil {
		return nil, err
	}
	if last > 0 {
		retain.LastRunAt = &last
	}
	failing, err := s.cfg.Q.CountOwnerMemorySourcesFailing(ctx)
	if err != nil {
		return nil, err
	}
	switch {
	case failing > 0:
		retain.LastStatus = new(apigen.SystemJobLastFailed)
		retain.LastDetail = new(fmt.Sprintf("%d sources failing", failing))
	case retain.LastRunAt != nil:
		retain.LastStatus = new(apigen.SystemJobLastOk)
	}

	curate := apigen.SystemJob{
		ID: "memory.curate", Kind: apigen.SystemJobMemoryCurate, Enabled: enabled,
		EverySeconds: new(int(curateInterval.Seconds())), LastRunAt: st.LastCuratedAt,
	}
	var cur apigen.OwnerMemoryCuration
	if st.LastCuration != nil && json.Unmarshal([]byte(*st.LastCuration), &cur) == nil && cur.Error != nil && *cur.Error != "" {
		curate.LastStatus = new(apigen.SystemJobLastFailed)
		curate.LastDetail = new(truncate(*cur.Error, 199))
	} else if st.LastCuratedAt != nil {
		curate.LastStatus = new(apigen.SystemJobLastOk)
	}
	if enabled && st.LastCuratedAt != nil {
		curate.NextRunAt = new(*st.LastCuratedAt + curateInterval.Milliseconds())
	}
	return []apigen.SystemJob{retain, curate}, nil
}
