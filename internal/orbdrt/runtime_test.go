package orbdrt

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// 拨号退避：每次等待在 [cur/2, cur] 之间随机；短暂建连不重置退避，稳定在线 linkStableAfter 之后才重置。
func TestLinkBackoffJitterAndStableReset(t *testing.T) {
	lo := func(n int64) int64 { return 0 }
	hi := func(n int64) int64 { return n - 1 }
	var b linkBackoff
	assert.Equal(t, backoffMin/2, b.delay(0, lo))
	assert.Equal(t, backoffMin*2, b.delay(0, hi), "连不上：翻倍")
	assert.Equal(t, backoffMin*2, b.delay(time.Second, lo), "只在线 1s：不重置，继续翻倍（下界为一半）")
	for range 10 {
		b.delay(time.Second, lo)
	}
	assert.Equal(t, backoffMax, b.delay(time.Second, hi), "封顶")
	assert.Equal(t, backoffMin/2, b.delay(linkStableAfter, lo), "稳定在线后重置")

	// 随机部分真的取自 randN：同一档位上不同的随机数给出不同的等待
	var x, y linkBackoff
	assert.NotEqual(t, x.delay(0, func(int64) int64 { return 1 }), y.delay(0, func(int64) int64 { return 2 }))
}
