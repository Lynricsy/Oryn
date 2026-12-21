package threads_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/Lynricsy/Oryn/internal/threads"
)

func TestPresenceMostRecentActive(t *testing.T) {
	var p threads.Presence
	now := time.Unix(1000, 0)
	const idle = 2 * time.Minute
	p.Focus("legacy", "T-1")
	p.Report("left", true, "desktop", now)
	p.Report("left", false, "desktop", now)
	p.Report("gone", true, "web", now)
	p.Drop("gone")
	p.Report("expired", true, "web", now.Add(-idle))
	assert.Empty(t, p.MostRecentActive(now, idle), "仅有焦点、离开、断开或刚好满两分钟的连接不能接收操作")

	p.Report("b", true, "mobile", now.Add(-idle+time.Nanosecond))
	assert.Equal(t, "b", p.MostRecentActive(now, idle), "不必聚焦线程，未满两分钟仍可接收")
	p.Report("a", true, "web", now.Add(-idle+time.Nanosecond))
	assert.Equal(t, "a", p.MostRecentActive(now, idle), "同一时刻按连接 ID 排序")
	p.Report("b", true, "mobile", now)
	assert.Equal(t, "b", p.MostRecentActive(now, idle), "最近活跃时间优先于连接 ID")
}
