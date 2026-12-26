package coord

import (
	"context"
	"time"

	"github.com/Lynricsy/Oryn/internal/bots"
)

// ownerTime 把一个时刻写成主人看的样子，用在通知与确认卡的正文里：「12月27日 09:00」/「Dec 27, 09:00」，不在今年时带年份。
func (s *Service) ownerTime(ctx context.Context, ms int64, en bool) string {
	loc := s.ownerLocation(ctx)
	t := time.UnixMilli(ms).In(loc)
	layout := "1月2日 15:04"
	if en {
		layout = "Jan 2, 15:04"
	}
	if t.Year() != s.cfg.Now().In(loc).Year() {
		layout = "2006年" + layout
		if en {
			layout = "Jan 2, 2006, 15:04"
		}
	}
	if loc == time.UTC {
		layout += " UTC"
	}
	return t.Format(layout)
}

// ownerLocation 是主人的时区：统计与预算里设的；没设过时用主 Bot 每日回顾的（开着时由主人的浏览器写入），都没有时 UTC。
// 预算没有金额而时区是 UTC 也算没设过，与设置页同一口径。
func (s *Service) ownerLocation(ctx context.Context) *time.Location {
	if b, err := s.st.Q.GetBudget(ctx); err == nil && (b.Timezone != "UTC" || b.DailyUsd != nil || b.MonthlyUsd != nil) {
		return s.gateLocation(ctx)
	}
	if b, err := s.st.Q.GetBotRecap(ctx, bots.PrimaryID); err == nil && b.RecapEnabled == 1 {
		if loc, err := time.LoadLocation(b.RecapTz); err == nil {
			return loc
		}
	}
	return time.UTC
}
