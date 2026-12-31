package relayquota

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func decode(t *testing.T, s string) any {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal([]byte(s), &v))
	return v
}

// 主人贴的那段原样能用。
func TestContractSmoothShape(t *testing.T) {
	list, issues, ok := contract(decode(t, `{"name": "Budget", "windows": [{"label": "Tokens", "used": 40, "of": 200, "resets_at": "2027-02-01", "minutes": 43200}]}`))
	require.True(t, ok)
	assert.Empty(t, issues)
	require.Len(t, list, 1)
	w := list[0].Windows[0]
	assert.Nil(t, list[0].Vendor)
	assert.InDelta(t, 0.2, *w.UsedFraction, 1e-9)
	assert.InDelta(t, 40, *w.Used, 0)
	assert.InDelta(t, 200, *w.Limit, 0)
	assert.Equal(t, (30 * 24 * time.Hour).Milliseconds(), *w.WindowMs)
	assert.Equal(t, time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), *w.ResetsAt)
}

// 一处写错只丢那一个窗口，并指出是哪个字段。
func TestContractFieldRules(t *testing.T) {
	for _, tc := range []struct {
		window   string
		fraction float64 // < 0 表示这个窗口被丢掉
		code     apigen.RelayQuotaIssueCode
		field    string
	}{
		{`{"used": 42}`, 0.42, "", ""},
		{`{"used": "42.5"}`, 0.425, "", ""},
		{`{"used": -3}`, 0, "", ""},
		{`{"used": 130}`, 1.3, "", ""},
		{`{"used": 84, "of": "200"}`, 0.42, "", ""},
		{`{"used": 0.42}`, 0.0042, apigen.RelayIssueLooksFraction, "used"},
		{`{"used": 0.5, "of": 2}`, 0.25, "", ""},
		{`{"used": 42, "resets_at": null, "minutes": null}`, 0.42, "", ""},
		{`{"used": "42%"}`, -1, apigen.RelayIssueNotNumber, "used"},
		{`{}`, -1, apigen.RelayIssueMissing, "used"},
		{`{"used": 1, "of": 0}`, -1, apigen.RelayIssueNotPositive, "of"},
		{`{"used": 1, "minutes": 1e300}`, -1, apigen.RelayIssueNotNumber, "minutes"},
		{`{"used": 1, "resets_at": "明天"}`, -1, apigen.RelayIssueNotTime, "resets_at"},
		{`{"used": 1, "resets_at": "2027-02-30"}`, -1, apigen.RelayIssueNotTime, "resets_at"},
		{`{"used": 1, "label": 5}`, -1, apigen.RelayIssueNotText, "label"},
	} {
		t.Run(tc.window, func(t *testing.T) {
			list, issues, ok := contract(decode(t, `{"version":1,"accounts":[{"name":"a","windows":[{"used":9},`+tc.window+`]}]}`))
			require.True(t, ok)
			ws := list[0].Windows
			if tc.fraction < 0 {
				require.Len(t, ws, 1, "别的窗口照常")
			} else {
				require.Len(t, ws, 2)
				assert.InDelta(t, tc.fraction, *ws[1].UsedFraction, 1e-9)
			}
			if tc.code == "" {
				assert.Empty(t, issues)
				return
			}
			require.Len(t, issues, 1)
			assert.Equal(t, tc.code, issues[0].Code)
			assert.Equal(t, "accounts[0].windows[1]."+tc.field, issues[0].Path)
		})
	}
}

func TestContractAccounts(t *testing.T) {
	list, issues, ok := contract(decode(t, `{"accounts":[
		{"name":" Fox@Example.com ","provider":"Anthropic","plan":"Max\u202e 20x\u0007","windows":[{"used":3,"unit":"usd"}]},
		{"name":"old","provider":"chatgpt","error":"login_expired"},
		{"name":"x","provider":"nope","error":"weird"},
		{"provider":"claude","windows":[]},
		7]}`))
	require.True(t, ok)
	require.Len(t, list, 3)
	assert.Equal(t, "claude:fox@example.com", list[0].Key)
	assert.Equal(t, "Max 20x", *list[0].Plan, "控制字符与双向控制符去掉")
	assert.Nil(t, list[0].Windows[0].UsedFraction, "有单位没上限：只有用量")
	assert.InDelta(t, 3, *list[0].Windows[0].Used, 0)
	assert.Equal(t, apigen.RelayQuotaLoginExpired, *list[1].Error)
	assert.Equal(t, apigen.RelayQuotaUnavailable, *list[2].Error)
	assert.Nil(t, list[2].Vendor)
	require.Len(t, issues, 2)
	assert.Equal(t, "accounts[3].name", issues[0].Path)
	assert.Equal(t, "accounts[4]", issues[1].Path)

	_, issues, ok = contract(decode(t, `{"version":2,"accounts":[{"name":"a","windows":[{"used":1}]}]}`))
	require.True(t, ok)
	assert.Equal(t, apigen.RelayIssueVersion, issues[0].Code)

	list, issues, ok = contract(decode(t, `{"accounts":[]}`))
	assert.True(t, ok)
	assert.Empty(t, list)
	assert.Empty(t, issues, "没有账号不算出错")

	for other, want := range map[string]apigen.RelayQuotaIssue{
		`{"error":{"message":"no such route"}}`: {Code: apigen.RelayIssueMissing, Path: "accounts"},
		`{"object":"list","data":[]}`:           {Code: apigen.RelayIssueMissing, Path: "accounts"},
		`{"name":"a@example.com"}`:              {Code: apigen.RelayIssueMissing, Path: "windows"},
		`"hi"`:                                  {Code: apigen.RelayIssueNotObject, Got: new(`"hi"`)},
	} {
		_, issues, ok = contract(decode(t, other))
		assert.False(t, ok, other)
		assert.Equal(t, []apigen.RelayQuotaIssue{want}, issues, other)
	}
}

func TestMoment(t *testing.T) {
	want := time.Date(2026, 12, 27, 16, 20, 0, 0, time.UTC).UnixMilli()
	for _, v := range []any{"2026-12-27T16:20:00Z", "2026-12-27 16:20", "2026-12-28T00:20:00+08:00", float64(want / 1000), float64(want)} {
		got, ok := moment(v)
		assert.True(t, ok, v)
		assert.Equal(t, want, got, v)
	}
	for _, v := range []any{float64(0), float64(-1), 1e300, "", nil, true} {
		_, ok := moment(v)
		assert.False(t, ok, v)
	}
}

func TestCodexLB(t *testing.T) {
	list, ok := codexLB(decode(t, `{"limits":[{"limit_type":"cost_usd","limit_window":"7d","max_value":5,"current_value":5}],
		"upstream_limits":[{"limit_type":"credits","limit_window":"5h","max_value":225,"current_value":153,"remaining_value":72,"model_filter":null,"reset_at":"2026-12-27T16:20:00Z","source":"aggregate"},
		{"limit_type":"credits","limit_window":"monthly","max_value":100,"current_value":1,"reset_at":"2027-01-01T00:00:00Z"}]}`), "pool")
	require.True(t, ok)
	require.Len(t, list, 1)
	assert.Equal(t, "chatgpt", *list[0].Vendor)
	require.Len(t, list[0].Windows, 2)
	assert.InDelta(t, 0.68, *list[0].Windows[0].UsedFraction, 1e-9)
	assert.Equal(t, (5 * time.Hour).Milliseconds(), *list[0].Windows[0].WindowMs)

	// sub2api 同一路径上的是密钥的美元上限，不能当成订阅额度
	_, ok = codexLB(decode(t, `{"mode":"quota_limited","rate_limits":[{"window":"5h","limit":10,"used":2}]}`), "x")
	assert.False(t, ok)
}

func claudeHeaders(prefix, org, used, reset string) http.Header {
	h := http.Header{}
	h.Set(prefix+"anthropic-ratelimit-unified-5h-utilization", used)
	h.Set(prefix+"anthropic-ratelimit-unified-5h-reset", reset)
	h.Set(prefix+"anthropic-ratelimit-unified-7d_opus-utilization", "0.58")
	if org != "" {
		h.Set(prefix+"anthropic-organization-id", org)
	}
	return h
}

func TestHeaders(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	for _, prefix := range []string{"", "llm_provider-"} {
		s, ok := fromHeaders(claudeHeaders(prefix, "org-1", "0.42", "1798380000"), now)
		require.True(t, ok, prefix)
		assert.Equal(t, "claude", s.vendor)
		assert.Equal(t, "org-1", s.org)
		require.Len(t, s.windows, 2)
		assert.InDelta(t, 0.42, *s.windows[0].UsedFraction, 1e-9)
		assert.Equal(t, int64(1798380000000), *s.windows[0].ResetsAt)
		assert.Equal(t, "Opus", *s.windows[1].Model)
	}
	h := http.Header{}
	h.Set("x-codex-primary-used-percent", "38")
	h.Set("x-codex-primary-window-minutes", "300")
	h.Set("x-codex-primary-reset-after-seconds", "60")
	h.Set("x-codex-plan-type", "plus")
	s, ok := fromHeaders(h, now)
	require.True(t, ok)
	assert.InDelta(t, 0.38, *s.windows[0].UsedFraction, 1e-9)
	assert.Equal(t, now.Add(time.Minute).UnixMilli(), *s.windows[0].ResetsAt)

	_, ok = fromHeaders(http.Header{"Anthropic-Ratelimit-Requests-Remaining": {"9"}}, now)
	assert.False(t, ok, "按量付费的速率限制不是订阅额度")
}

// 没带组织编号、重置时刻又对不上：后面不止一个账号，不显示会来回跳的数。
func TestHeadersMixedAccounts(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	see := func(o *observed, org, used string, reset time.Duration, at time.Time) {
		h := http.Header{}
		h.Set("anthropic-ratelimit-unified-5h-utilization", used)
		h.Set("anthropic-ratelimit-unified-5h-reset", strconv.FormatInt(now.Add(reset).Unix(), 10))
		h.Set("anthropic-organization-id", org)
		s, ok := fromHeaders(h, at)
		require.True(t, ok)
		o.add(s)
	}
	same := &observed{}
	see(same, "", "0.1", time.Hour, now)
	see(same, "", "0.2", time.Hour+time.Minute, now)
	see(same, "", "0.01", 6*time.Hour, now.Add(2*time.Hour)) // 上一轮已经重置
	r, ok := same.reading("p", now.Add(2*time.Hour))
	require.True(t, ok)
	assert.Len(t, r.Accounts, 1)
	assert.Empty(t, r.Issues)

	mixed := &observed{}
	see(mixed, "", "0.1", time.Hour, now)
	see(mixed, "", "0.7", 3*time.Hour, now)
	r, _ = mixed.reading("p", now)
	assert.Empty(t, r.Accounts)
	require.Len(t, r.Issues, 1)
	assert.Equal(t, apigen.RelayIssueMixedAccounts, r.Issues[0].Code)

	split := &observed{}
	see(split, "org-a", "0.1", time.Hour, now)
	see(split, "org-b", "0.7", 3*time.Hour, now)
	r, _ = split.reading("p", now)
	assert.Len(t, r.Accounts, 2, "带组织编号的按账号分开")
	assert.NotEqual(t, r.Accounts[0].Key, r.Accounts[1].Key)
}

// 只有一个账号又读不到时，可以直接写名字和原因。
func TestSingleAccountError(t *testing.T) {
	list, issues, ok := contract(decode(t, `{"name":"a@example.com","provider":"claude","error":"login_expired"}`))
	require.True(t, ok)
	assert.Empty(t, issues)
	require.Len(t, list, 1)
	assert.Equal(t, apigen.RelayQuotaLoginExpired, *list[0].Error)
}
