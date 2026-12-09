package host

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
)

// 两种报告写法（蛇形 / 驼峰、嵌套的 remaining、秒 / 毫秒 / RFC 3339 的重置时刻）都解析得出；剩余比例未知的桶不列出，
// 停用的桶照列；前后夹着日志行也能取出 JSON。
func TestParseUsage(t *testing.T) {
	out := []byte(`log: refreshing token
{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
 {"name":"Gemini models","buckets":[
  {"id":"gemini-5h","name":"5 hours","window":"5h","remaining_fraction":0.25,"reset_time":"2026-12-07T10:00:00Z"},
  {"id":"gemini-7d","name":"7 days","window":"weekly","remaining":{"remainingFraction":1},"reset_time":"1765101600"},
  {"id":"unknown","name":"no data"},
  {"id":"paused","name":"5 hours","disabled":true}]},
 {"displayName":"Claude and GPT","buckets":[
  {"bucketId":"3p-7d","displayName":"7 days","remainingFraction":0.5,"resetTime":1765101600000},
  {"bucket_id":"3p-5h","display_name":"5 hours","remaining":{"case":"remainingFraction","value":0}}]}]}}}
done`)
	got, err := parseUsage(out)
	require.NoError(t, err)
	reset := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC).UnixMilli()
	assert.Equal(t, []agyapi.QuotaGroup{
		{Name: "Gemini models", Buckets: []agyapi.QuotaBucket{
			{ID: "gemini-5h", Name: "5 hours", Window: "5h", RemainingFraction: 0.25, ResetTime: reset},
			{ID: "gemini-7d", Name: "7 days", Window: "weekly", RemainingFraction: 1, ResetTime: 1765101600000},
			{ID: "paused", Name: "5 hours", Disabled: true},
		}},
		{Name: "Claude and GPT", Buckets: []agyapi.QuotaBucket{
			{ID: "3p-7d", Name: "7 days", RemainingFraction: 0.5, ResetTime: 1765101600000},
			{ID: "3p-5h", Name: "5 hours", RemainingFraction: 0},
		}},
	}, got)

	_, err = parseUsage([]byte(`{"status":"ERROR","error":{"message":"You are not logged in"}}`))
	var re *reportError
	require.ErrorAs(t, err, &re)
	assert.Contains(t, err.Error(), "You are not logged in", "报告失败时带 agy 的原话")

	_, err = parseUsage([]byte(`{"status":"SUCCESS","command":{"name":"usage","data":{}}}`))
	assert.ErrorContains(t, err, "没有 groups")
	_, err = parseUsage([]byte("Usage: agy [command]\n"))
	assert.ErrorContains(t, err, "没有 JSON")
	got, err = parseUsage([]byte(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[]}}}`))
	require.NoError(t, err)
	assert.Empty(t, got, "没有额度组不是错误（例如网关模式下的 agy）")
}

// 先 `agy usage`；结果缓存 5 分钟，过期或强制刷新才重新查。
func TestQuotaUsageAndCache(t *testing.T) {
	bin, dir := newFakeAgy(t, "")
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	h := testHost(t, bin, Options{Now: func() time.Time { return now }})
	_, ok := h.CachedQuota()
	assert.False(t, ok)

	q, err := h.Quota(context.Background())
	require.NoError(t, err)
	require.Len(t, q.Groups, 1)
	assert.Equal(t, "Gemini", q.Groups[0].Name)
	assert.Equal(t, now.UnixMilli(), q.FetchedAt)
	usageCalls := func() int {
		n := 0
		for _, c := range lines(t, filepath.Join(dir, "calls")) {
			if c == "--gemini_dir_"+h.GeminiDir()+"_usage_--output-format_json" {
				n++
			}
		}
		return n
	}
	assert.Equal(t, 1, usageCalls(), "其它子命令用顶层的 --gemini_dir 指向同一份凭据")

	now = now.Add(4 * time.Minute)
	_, err = h.Quota(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, usageCalls(), "5 分钟内用缓存")
	cached, ok := h.CachedQuota()
	assert.True(t, ok)
	assert.Equal(t, q, cached)

	_, err = h.RefreshQuota(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, usageCalls(), "强制刷新不看缓存")

	now = now.Add(6 * time.Minute)
	_, err = h.Quota(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 3, usageCalls(), "过期后重新查")
}

// 旧 agy 没有 usage 子命令：退到 `agy -p /usage`；两者都失败时报两者的原因，沿用上次成功的额度组，
// 失败结果只缓存 1 分钟。
func TestQuotaFallback(t *testing.T) {
	bin, dir := newFakeAgy(t, "usage-old")
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	h := testHost(t, bin, Options{Now: func() time.Time { return now }})

	q, err := h.Quota(context.Background())
	require.NoError(t, err)
	require.Len(t, q.Groups, 1)
	assert.Equal(t, "Claude", q.Groups[0].Name, "退到 -p /usage 的结果")
	calls := lines(t, filepath.Join(dir, "calls"))
	require.Len(t, calls, 3, "--version、usage、-p /usage 各一次")
	assert.Contains(t, calls[2], "-p_/usage_--output-format_json_--print-timeout_")

	setMode(t, dir, "usage-old print-fail")
	now = now.Add(6 * time.Minute)
	q, err = h.RefreshQuota(context.Background())
	require.Error(t, err)
	assert.Contains(t, q.Error, "agy usage：")
	assert.Contains(t, q.Error, "You are not logged in")
	assert.Equal(t, "Claude", q.Groups[0].Name, "失败时沿用上次成功的额度组")

	n := len(lines(t, filepath.Join(dir, "calls")))
	now = now.Add(30 * time.Second)
	_, err = h.Quota(context.Background())
	require.Error(t, err)
	assert.Len(t, lines(t, filepath.Join(dir, "calls")), n, "失败结果缓存 1 分钟")
	now = now.Add(time.Minute)
	setMode(t, dir, "")
	_, err = h.Quota(context.Background())
	require.NoError(t, err, "失败缓存过期后重新查")
}

func TestResetTime(t *testing.T) {
	for in, want := range map[any]int64{
		1765101600.0:                  1765101600000,
		1765101600000.0:               1765101600000,
		"1765101600":                  1765101600000,
		"2026-12-07T10:00:00.5+08:00": time.Date(2026, 12, 7, 2, 0, 0, 500e6, time.UTC).UnixMilli(),
		"next week":                   0,
		"":                            0,
		true:                          0,
		-5.0:                          0,
	} {
		assert.Equal(t, want, resetTime(in), "%v", in)
	}
}
