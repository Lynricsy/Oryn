package billing

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestOfKey(t *testing.T) {
	for _, c := range []struct {
		host, key string
		want      Mode
	}{
		{"api.anthropic.com", "sk-ant-api03-x", Metered},
		{"API.OpenAI.com", "sk-proj-x", Metered},
		{"api.anthropic.com", "sk-ant-oat01-x", Unknown},         // 订阅账号签发的长期令牌
		{"relay.example.com", "sk-ant-api03-x", Unknown},         // 中转站
		{"generativelanguage.googleapis.com", "AIza-x", Unknown}, // 有免费档
		{"api.openai.com.evil.example", "sk-x", Unknown},         // 只认完整主机名
	} {
		require.Equal(t, c.want, OfKey(c.host, c.key), "%s %s", c.host, c.key)
	}
}

func TestOfPlan(t *testing.T) {
	require.Equal(t, Unknown, OfPlan(nil), "没有额度读数")
	require.Equal(t, Subscription, OfPlan([]float64{0.2, 0.94}))
	require.Equal(t, Unknown, OfPlan([]float64{0.2, 0.96}), "快用满时可能转按量，不断言")
}

func TestTracker(t *testing.T) {
	now := time.UnixMilli(1_790_000_000_000)
	tr := &Tracker{now: func() time.Time { return now }}
	at := func(d time.Duration) int64 { return now.Add(d).UnixMilli() }

	require.Equal(t, Unknown, tr.At("o1", "anthropic", "m", at(0)), "没见过请求")
	end := tr.Begin("o1", "anthropic", Subscription)
	require.Equal(t, Subscription, tr.At("o1", "anthropic", "m", at(0)))
	require.Equal(t, Unknown, tr.At("o2", "anthropic", "m", at(0)), "别的 orb")
	require.Equal(t, Unknown, tr.At("o1", "openai", "m", at(0)), "别的供应商")
	require.Equal(t, Unknown, tr.At("o1", "anthropic", "m", at(-2*time.Hour)), "控制面还没见过它时开始的旧请求")

	// 很长的一次请求：结束时才入库，时间可能记成结束时刻
	now = now.Add(20 * time.Minute)
	require.Equal(t, Subscription, tr.At("o1", "anthropic", "m", at(0)))
	end()
	end() // 重复调用不多减
	now = now.Add(10 * time.Minute)
	require.Equal(t, Unknown, tr.At("o1", "anthropic", "m", at(0)), "之后没有经过控制面的请求")

	// 换成 API key：前后各一分钟分不清，之后按新的
	tr.Begin("o1", "anthropic", Metered)()
	require.Equal(t, Unknown, tr.At("o1", "anthropic", "m", at(0)))
	require.Equal(t, Unknown, tr.At("o1", "anthropic", "m", at(-15*time.Minute)), "换之前的请求不能算成新的方式")
	now = now.Add(2 * time.Minute)
	tr.Begin("o1", "anthropic", Metered)()
	require.Equal(t, Metered, tr.At("o1", "anthropic", "m", at(0)))
	require.Equal(t, Unknown, tr.At("o1", "anthropic", "x:free", at(0)))

	// 变成判断不了的凭据后，旧结论作废
	tr.Begin("o1", "anthropic", Unknown)()
	now = now.Add(2 * time.Minute)
	tr.Begin("o1", "anthropic", Unknown)()
	require.Equal(t, Unknown, tr.At("o1", "anthropic", "m", at(0)))

	// 久不用的记录会清掉
	now = now.Add(keep + 2*time.Hour)
	tr.Begin("o9", "x", Unknown)()
	require.Len(t, tr.m, 1)
}
