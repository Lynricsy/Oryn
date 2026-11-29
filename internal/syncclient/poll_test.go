package syncclient

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// 连续无变化时从 base 起翻倍到上限，有变化立即回到 base。
func TestPollDelayBacksOffWhileIdle(t *testing.T) {
	p := pollDelay{base: 3 * time.Second}
	var got []time.Duration
	for range 6 {
		got = append(got, p.next())
	}
	assert.Equal(t, []time.Duration{
		3 * time.Second, 6 * time.Second, 12 * time.Second, 24 * time.Second, maxIdleInterval, maxIdleInterval,
	}, got)

	p.changed()
	assert.Equal(t, 3*time.Second, p.next(), "取到新状态后回到 base")
	assert.Equal(t, 6*time.Second, p.next())
}

// base 超过退避上限时不退避；base 为 0（测试）时始终为 0。
func TestPollDelayBounds(t *testing.T) {
	long := pollDelay{base: time.Minute}
	for range 3 {
		assert.Equal(t, time.Minute, long.next())
	}
	zero := pollDelay{}
	for range 3 {
		assert.Zero(t, zero.next())
	}
}
