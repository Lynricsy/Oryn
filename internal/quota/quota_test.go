package quota

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/apigen"
)

var now = time.UnixMilli(1_800_000_000_000)

const hour = int64(3_600_000)

func in(hours int64) *int64 { return new(now.UnixMilli() + hours*hour) }

func TestModelBrand(t *testing.T) {
	for id, want := range map[string]string{
		"claude-opus-5-5": "anthropic", "GPT-4o": "openai", "o3-mini": "openai", "o1": "openai", "olmo-3": "",
		"deepseek-r1-distill-qwen-32b": "deepseek", "openrouter/qwen/foo:free": "qwen", "command-r-plus": "cohere",
		"house-long": "", "lingo-1": "", "google/unknown-x": "gemini", "google-vertex/unknown-x": "", "": "",
	} {
		assert.Equal(t, want, ModelBrand(id), id)
	}
}

func TestCovers(t *testing.T) {
	assert.True(t, Covers("", "gpt-6"))
	assert.True(t, Covers("Opus", "claude-opus-5"))
	assert.False(t, Covers("Opus", "claude-sonnet-5"))
	assert.True(t, Covers("Claude and GPT", "gpt-oss-120b"))
	assert.False(t, Covers("Gemini models", "claude-sonnet-5"))
	assert.True(t, Covers("Gemini Pro", "gemini-3.5-pro"))
}

func chat(ids ...string) (out []Model) {
	for _, id := range ids {
		out = append(out, Model{Provider: "p", ID: id, Chat: true})
	}
	return out
}

func acct(vendor, name string, w ...apigen.RelayQuotaWindow) apigen.RelayQuotaAccount {
	a := apigen.RelayQuotaAccount{Key: vendor + ":" + name, Name: name, Windows: w}
	if vendor != "" {
		a.Vendor = &vendor
	}
	return a
}

func relay(mode apigen.RelayQuotaMode, b apigen.RelayQuotaBindings, a ...apigen.RelayQuotaAccount) apigen.RelayQuota {
	return apigen.RelayQuota{Provider: "p", Mode: mode, Bindings: b, Reading: apigen.RelayQuotaReading{Accounts: a}}
}

func TestMarkRelay(t *testing.T) {
	mixed := chat("claude-opus-5-5", "claude-sonnet-5", "gpt-6", "house-long")
	for name, c := range map[string]struct {
		models []Model
		q      apigen.RelayQuota
		want   []string
		auto   bool
	}{
		"同一家的自动对上":      {mixed, relay("auto", nil, acct("claude", "a"), acct("chatgpt", "b")), []string{"claude-opus-5-5", "claude-sonnet-5"}, true},
		"没说哪家、模型只有一家":   {chat("glm-5", "glm-4"), relay("auto", nil, acct("", "Budget")), []string{"glm-5", "glm-4"}, true},
		"没说哪家、模型有几家":    {mixed, relay("auto", nil, acct("", "Budget")), []string{}, false},
		"没说哪家、不止一个账号":   {chat("glm-5"), relay("auto", nil, acct("", "Budget"), acct("claude", "a")), []string{}, false},
		"一份管几家的不按厂家对":   {chat("gemini-3.5-pro", "claude-opus-5-5"), relay("auto", nil, acct("antigravity", "a")), []string{}, false},
		"单独地址没确认过不算":    {mixed, relay("url", nil, acct("claude", "a")), []string{}, true},
		"照主人选的":         {mixed, relay("url", apigen.RelayQuotaBindings{"claude:a": {"model:house-long"}}, acct("claude", "a")), []string{"house-long"}, true},
		"主人清空过的不再自动对回来": {mixed, relay("auto", apigen.RelayQuotaBindings{"claude:a": {}}, acct("claude", "a")), []string{}, true},
		"全部模型":          {mixed, relay("auto", apigen.RelayQuotaBindings{":x": {"*"}}, acct("", "x")), []string{"claude-opus-5-5", "claude-sonnet-5", "gpt-6", "house-long"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			NewCatalog(c.models).MarkRelay(&c.q)
			got := c.q.Reading.Accounts[0]
			assert.Equal(t, c.want, got.Models)
			assert.Equal(t, c.auto, got.Auto != nil)
		})
	}

	q := relay("auto", nil, acct("claude", "a", apigen.RelayQuotaWindow{Model: new("Opus")}))
	shared := q.Reading.Accounts
	NewCatalog(mixed).MarkRelay(&q)
	assert.Equal(t, []string{"claude-opus-5-5"}, q.Reading.Accounts[0].Windows[0].Models)
	assert.Nil(t, shared[0].Models, "不改服务里存着的那份")
	assert.Nil(t, shared[0].Windows[0].Models)
}

// 直接登录的一个账号：fetched 是几小时前读的。
func login(fetched int64, limits ...apigen.ProviderLoginLimit) apigen.ProviderLoginAccount {
	return apigen.ProviderLoginAccount{Type: "oauth", Quota: &apigen.ProviderLoginQuota{FetchedAt: *in(-fetched), Limits: limits}}
}

func lim(label, scope string, used float64, reset *int64) apigen.ProviderLoginLimit {
	l := apigen.ProviderLoginLimit{Label: label, UsedFraction: &used, ResetsAt: reset}
	if scope != "" {
		l.Scope = &scope
	}
	return l
}

func TestStatusLogins(t *testing.T) {
	expired := apigen.ProviderLoginAccount{Type: "oauth", Disabled: new(true)}
	refused, allowed := lim("5h", "", 0.97, in(2)), lim("5h", "", 1, in(2))
	refused.Status, allowed.Status = new("exhausted"), new("warning")
	for name, c := range map[string]struct {
		accounts []apigen.ProviderLoginAccount
		model    string
		state    apigen.QuotaState
		resume   *int64
	}{
		"还有":                {[]apigen.ProviderLoginAccount{login(0, lim("5h", "", 0.9, in(2)))}, "claude-opus-5", "available", nil},
		"两个窗口用完等最晚的":        {[]apigen.ProviderLoginAccount{login(0, lim("5h", "", 1, in(2)), lim("7d", "", 1, in(50)))}, "claude-opus-5", "exhausted", in(50)},
		"Opus 用完管不到别的模型":    {[]apigen.ProviderLoginAccount{login(0, lim("5h", "", 0.2, in(2)), lim("7d", "Opus", 1, in(50)))}, "claude-sonnet-5", "available", nil},
		"Opus 用完":           {[]apigen.ProviderLoginAccount{login(0, lim("5h", "", 0.2, in(2)), lim("7d", "Opus", 1, in(50)))}, "claude-opus-5", "exhausted", in(50)},
		"两个账号有一个还能用":        {[]apigen.ProviderLoginAccount{login(0, lim("5h", "", 1, in(2))), login(0, lim("5h", "", 0.3, in(2)))}, "claude-opus-5", "available", nil},
		"两个账号都用完等最早的":       {[]apigen.ProviderLoginAccount{login(0, lim("5h", "", 1, in(4))), login(0, lim("5h", "", 1, in(2)))}, "claude-opus-5", "exhausted", in(2)},
		"失效的账号不算数":          {[]apigen.ProviderLoginAccount{expired, login(0, lim("5h", "", 1, in(4)))}, "claude-opus-5", "exhausted", in(4)},
		"只有失效的账号":           {[]apigen.ProviderLoginAccount{expired}, "claude-opus-5", "unknown", nil},
		"没有重置时间":            {[]apigen.ProviderLoginAccount{login(0, lim("5h", "", 1, nil))}, "claude-opus-5", "exhausted", nil},
		"有一个窗口不知道几点恢复":      {[]apigen.ProviderLoginAccount{login(0, lim("5h", "", 1, in(2)), lim("月", "", 1, nil))}, "claude-opus-5", "exhausted", nil},
		"重置过了还是旧数":          {[]apigen.ProviderLoginAccount{login(0, lim("5h", "", 1, in(-1)))}, "claude-opus-5", "unknown", nil},
		"重置过了但周额度也用完":       {[]apigen.ProviderLoginAccount{login(0, lim("5h", "", 1, in(-1)), lim("7d", "", 1, in(30)))}, "claude-opus-5", "exhausted", in(30)},
		"没读到新数、上次用完":        {[]apigen.ProviderLoginAccount{login(3, lim("5h", "", 1, in(1)))}, "claude-opus-5", "exhausted", in(1)},
		"没读到新数、上次还有":        {[]apigen.ProviderLoginAccount{login(3, lim("5h", "", 0.5, in(1)))}, "claude-opus-5", "unknown", nil},
		"一个用完一个说不准":         {[]apigen.ProviderLoginAccount{login(0, lim("5h", "", 1, in(2))), login(3, lim("5h", "", 0.5, in(1)))}, "claude-opus-5", "unknown", nil},
		"没读到新数、上次用完但没有重置时间": {[]apigen.ProviderLoginAccount{login(3, lim("5h", "", 1, nil))}, "claude-opus-5", "unknown", nil},
		"没读到新数、有一个窗口确定没重置":  {[]apigen.ProviderLoginAccount{login(3, lim("5h", "", 1, in(1)), lim("月", "", 1, nil))}, "claude-opus-5", "exhausted", nil},
		"没到 100% 就拒绝了":      {[]apigen.ProviderLoginAccount{login(0, refused)}, "claude-opus-5", "exhausted", in(2)},
		"到了 100% 还让用":       {[]apigen.ProviderLoginAccount{login(0, allowed)}, "claude-opus-5", "available", nil},
		"没有登录":              {nil, "claude-opus-5", "unknown", nil},
	} {
		t.Run(name, func(t *testing.T) {
			s := New(Config{Now: func() time.Time { return now }, Logins: func(context.Context, bool) (apigen.ProviderLoginList, error) {
				return apigen.ProviderLoginList{Providers: []apigen.ProviderLoginStatus{{Provider: "anthropic", Accounts: c.accounts}, {Provider: "stencil"}}}, nil
			}})
			got, err := s.Status(context.Background(), "anthropic", c.model)
			require.NoError(t, err)
			assert.Equal(t, c.state, got.State)
			assert.Equal(t, c.resume, got.ResumeAt)
			switch {
			case c.state == apigen.QuotaAvailable:
				assert.Nil(t, got.CheckAt)
			case c.resume != nil:
				assert.Equal(t, c.resume, got.CheckAt)
			case c.state == apigen.QuotaExhausted:
				assert.Nil(t, got.CheckAt, "没有重置时间：等不来，不能让人拿空值当现在")
			case got.Reason == nil:
				assert.Equal(t, now.Add(askAgain).UnixMilli(), *got.CheckAt)
			}
		})
	}
}

// 到点以后的第一问要拿到新读数；用完的数在重置前不重读；读不到就是不知道，一分钟内不反复重读。
func TestStatusRereads(t *testing.T) {
	clock, fresh, refreshes := now, 1.0, 0
	reset := *in(1)
	var fail error
	s := New(Config{Now: func() time.Time { return clock }, Logins: func(_ context.Context, refresh bool) (apigen.ProviderLoginList, error) {
		if refresh {
			refreshes++
			if fail != nil {
				return apigen.ProviderLoginList{}, fail
			}
			if clock.UnixMilli() >= reset {
				fresh, reset = 0.02, reset+5*hour
			}
		}
		a := login(0, lim("5h", "", fresh, &reset))
		a.Quota.FetchedAt = clock.UnixMilli()
		return apigen.ProviderLoginList{Providers: []apigen.ProviderLoginStatus{{Provider: "anthropic", Accounts: []apigen.ProviderLoginAccount{a}}}}, nil
	}})
	ask := func() apigen.QuotaStatus {
		got, err := s.Status(context.Background(), "anthropic", "claude-opus-5")
		require.NoError(t, err)
		return got
	}
	assert.Equal(t, apigen.QuotaExhausted, ask().State)
	assert.Zero(t, refreshes)

	clock, fail = clock.Add(time.Hour), errors.New("上游说：secret sk-123")
	got := ask()
	assert.Equal(t, apigen.QuotaUnknown, got.State)
	assert.Equal(t, clock.Add(askAgain).UnixMilli(), *got.CheckAt)
	assert.Equal(t, 1, refreshes)
	assert.Equal(t, apigen.QuotaUnknown, ask().State)
	assert.Equal(t, 1, refreshes)

	clock, fail = clock.Add(askAgain), nil
	assert.Equal(t, apigen.QuotaAvailable, ask().State)
	assert.Equal(t, 2, refreshes)
}

func TestStatusSignedOut(t *testing.T) {
	dead := apigen.ProviderLoginAccount{Type: "oauth", Disabled: new(true)}
	spent, ok := login(0, lim("5h", "", 1, in(4))), login(0, lim("5h", "", 0.2, in(4)))
	for name, c := range map[string]struct {
		accounts []apigen.ProviderLoginAccount
		want     apigen.QuotaStatus
	}{
		"全失效":      {[]apigen.ProviderLoginAccount{dead, dead}, apigen.QuotaStatus{State: "unknown", Reason: new(apigen.QuotaSignedOut), SignedOut: new(2)}},
		"一个失效一个用完": {[]apigen.ProviderLoginAccount{dead, spent}, apigen.QuotaStatus{State: "exhausted", ResumeAt: in(4), CheckAt: in(4), SignedOut: new(1), Window: &apigen.QuotaStatusWindow{Label: "5h"}}},
		"一个失效一个还有": {[]apigen.ProviderLoginAccount{ok, dead}, apigen.QuotaStatus{State: "available", SignedOut: new(1)}},
	} {
		for _, broken := range []bool{false, true} {
			s := New(Config{Now: func() time.Time { return now }, Logins: func(_ context.Context, refresh bool) (apigen.ProviderLoginList, error) {
				if refresh && broken {
					return apigen.ProviderLoginList{}, errors.New("读不到")
				}
				return apigen.ProviderLoginList{Providers: []apigen.ProviderLoginStatus{{Provider: "anthropic", Accounts: c.accounts}}}, nil
			}})
			got, err := s.Status(context.Background(), "anthropic", "claude-opus-5")
			require.NoError(t, err)
			if broken && c.want.State == apigen.QuotaAvailable {
				assert.Equal(t, apigen.QuotaUnknown, got.State, name)
				continue
			}
			assert.Equal(t, c.want, got, name)
		}
	}
}

// 供应商不给重置时间：用完了也要重读才知道恢复没有，读不到就不能再说用完。
func TestStatusNoResetTime(t *testing.T) {
	clock, used, refreshes := now, 1.0, 0
	var fail error
	limited := login(0, lim("5h", "", 1, in(9))) // 另一个账号知道几点恢复，也不能因此不重读
	for _, others := range [][]apigen.ProviderLoginAccount{nil, {limited}} {
		clock, used, refreshes, fail = now, 1.0, 0, nil
		s := New(Config{Now: func() time.Time { return clock }, Logins: func(_ context.Context, refresh bool) (apigen.ProviderLoginList, error) {
			if refresh {
				refreshes++
				if fail != nil {
					return apigen.ProviderLoginList{}, fail
				}
			}
			a := login(0, lim("5h", "", used, nil))
			a.Quota.FetchedAt = clock.UnixMilli()
			return apigen.ProviderLoginList{Providers: []apigen.ProviderLoginStatus{{Provider: "anthropic", Accounts: append([]apigen.ProviderLoginAccount{a}, others...)}}}, nil
		}})
		ask := func() apigen.QuotaStatus {
			got, err := s.Status(context.Background(), "anthropic", "claude-opus-5")
			require.NoError(t, err)
			return got
		}
		got := ask()
		assert.Equal(t, apigen.QuotaExhausted, got.State)
		if others == nil {
			assert.Nil(t, got.ResumeAt)
			assert.Nil(t, got.CheckAt)
		} else {
			assert.Equal(t, in(9), got.CheckAt)
		}
		assert.Equal(t, apigen.QuotaExhausted, ask().State)
		assert.Equal(t, 1, refreshes, "一分钟内不重复读")

		clock, fail = clock.Add(askAgain), errors.New("读不到")
		got = ask()
		assert.Equal(t, apigen.QuotaUnknown, got.State)
		assert.Equal(t, clock.Add(askAgain).UnixMilli(), *got.CheckAt)

		// 一分钟内不再读，但刚才那次没读到：不能拿旧数说用完，调用方会以为等不来而停住
		clock = clock.Add(10 * time.Second)
		got = ask()
		assert.Equal(t, apigen.QuotaUnknown, got.State)
		require.NotNil(t, got.CheckAt)
		assert.Equal(t, clock.Add(askAgain).UnixMilli(), *got.CheckAt)
		assert.Equal(t, 2, refreshes)

		clock, fail, used = clock.Add(askAgain), nil, 0.1
		assert.Equal(t, apigen.QuotaAvailable, ask().State)
		assert.Equal(t, 3, refreshes)
	}
}

// 重读整体成功、只有这个账号没读到时，Core 给的还是上次的报告：不能当成又确认了一次用完。
func TestStatusAccountNotReread(t *testing.T) {
	clock, fetched := now.Add(5*time.Minute), now
	s := New(Config{Now: func() time.Time { return clock }, Logins: func(context.Context, bool) (apigen.ProviderLoginList, error) {
		a := login(0, lim("5h", "", 1, nil))
		a.Quota.FetchedAt = fetched.UnixMilli()
		return apigen.ProviderLoginList{Providers: []apigen.ProviderLoginStatus{{Provider: "anthropic", Accounts: []apigen.ProviderLoginAccount{a}}}}, nil
	}})
	for _, later := range []time.Duration{0, 10 * time.Second} {
		clock = clock.Add(later)
		got, err := s.Status(context.Background(), "anthropic", "claude-opus-5")
		require.NoError(t, err)
		assert.Equal(t, apigen.QuotaUnknown, got.State, later)
		assert.NotNil(t, got.CheckAt, later)
	}
	clock = clock.Add(askAgain)
	fetched = clock // 这次读到了，确实还是用完
	got, err := s.Status(context.Background(), "anthropic", "claude-opus-5")
	require.NoError(t, err)
	assert.Equal(t, apigen.QuotaExhausted, got.State)
}

// 反代读得到、但它手里的数是很久以前的：没有重置时间就不能一直说用完。
func TestStatusRelayOldData(t *testing.T) {
	for name, c := range map[string]struct {
		source apigen.RelayQuotaSource
		seen   time.Duration
		reset  *int64
		want   apigen.QuotaState
	}{
		"刚读到":       {apigen.RelayQuotaContract, 0, nil, apigen.QuotaExhausted},
		"很旧":        {apigen.RelayQuotaContract, time.Hour, nil, apigen.QuotaUnknown},
		"很旧但知道几点重置": {apigen.RelayQuotaContract, time.Hour, in(2), apigen.QuotaExhausted},
		"响应头没法重读，等不来新的": {apigen.RelayQuotaHeaders, time.Hour, nil, apigen.QuotaExhausted},
	} {
		t.Run(name, func(t *testing.T) {
			q := apigen.RelayQuota{Provider: "p", Mode: apigen.RelayQuotaAuto, Bindings: apigen.RelayQuotaBindings{}, Reading: apigen.RelayQuotaReading{
				Source: c.source,
				Accounts: []apigen.RelayQuotaAccount{{Key: "claude:a", Name: "a", Vendor: new("claude"), SeenAt: new(now.Add(-c.seen).UnixMilli()),
					Windows: []apigen.RelayQuotaWindow{{WindowMs: new(5 * hour), UsedFraction: new(1.0), ResetsAt: c.reset}}}},
			}}
			s := New(Config{
				Now:    func() time.Time { return now },
				Models: func(context.Context) ([]Model, error) { return chat("claude-opus-5-5"), nil },
				Relay:  func(context.Context, string, bool) (apigen.RelayQuota, bool, error) { return q, true, nil },
			})
			got, err := s.Status(context.Background(), "p", "claude-opus-5-5")
			require.NoError(t, err)
			assert.Equal(t, c.want, got.State)
			assert.Equal(t, c.want == apigen.QuotaUnknown || c.reset != nil, got.CheckAt != nil)
		})
	}
}

// 只剩名字的账号不是读数：不能算成还有，也不能算成用完。全都这样时等不来，写明原因、不给再问的时间。
func TestStatusNamesOnly(t *testing.T) {
	const model = "claude-opus-5-5"
	again := new(now.Add(askAgain).UnixMilli())
	lost := apigen.QuotaStatus{State: apigen.QuotaUnknown, Reason: new(apigen.QuotaUnreadable)}
	wait := apigen.QuotaStatus{State: apigen.QuotaUnknown, CheckAt: again}
	for title, c := range map[string]struct {
		vendor string
		code   apigen.RelayQuotaErrorCode
		want   apigen.QuotaStatus
	}{
		"令牌不对":     {"claude", apigen.RelayErrUnauthorized, lost},
		"权限太大":     {"claude", apigen.RelayErrFullAccess, lost},
		"权限不够":     {"claude", apigen.RelayErrMissingPermission, lost},
		"之后又暂时连不上": {"claude", apigen.RelayErrTimeout, wait},
		"管的是别的模型":  {"chatgpt", apigen.RelayErrUnauthorized, wait},
	} {
		t.Run(title, func(t *testing.T) {
			a := acct(c.vendor, "gone")
			a.NoReading = new(true)
			q := relay(apigen.RelayQuotaAuto, nil, a)
			q.Reading.Error = &apigen.RelayQuotaError{Code: c.code}
			s := New(Config{
				Now:    func() time.Time { return now },
				Models: func(context.Context) ([]Model, error) { return chat(model, "gpt-6"), nil },
				Relay:  func(context.Context, string, bool) (apigen.RelayQuota, bool, error) { return q, true, nil },
			})
			got, err := s.Status(context.Background(), "p", model)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	gone := account{lost: true, stale: true, serves: always}
	one := func(used float64, stale bool) account {
		return account{stale: stale, serves: always, windows: []window{{label: "5h", resetsAt: *in(2), known: true, out: used >= 1}}}
	}
	for title, c := range map[string]struct {
		other account
		want  apigen.QuotaStatus
	}{
		"另一个还有":     {one(0.3, false), apigen.QuotaStatus{State: apigen.QuotaAvailable}},
		"另一个用完了":    {one(1, false), apigen.QuotaStatus{State: apigen.QuotaExhausted, ResumeAt: in(2), CheckAt: in(2), Window: &apigen.QuotaStatusWindow{Label: "5h"}}},
		"另一个暂时没读到":  {one(0.3, true), wait},
		"另一个登录失效":   {account{disabled: true, serves: always}, apigen.QuotaStatus{State: apigen.QuotaUnknown, Reason: new(apigen.QuotaUnreadable), SignedOut: new(1)}},
		"另一个不知道给谁用": {account{serves: func(string) (bool, bool) { return false, false }}, wait},
	} {
		got, _ := judge([]account{gone, c.other}, model, now)
		assert.Equal(t, c.want, got, title)
	}
}

func TestStatusRelay(t *testing.T) {
	full := func(reset *int64) apigen.RelayQuotaWindow {
		return apigen.RelayQuotaWindow{Label: new("5h"), WindowMs: new(5 * hour), UsedFraction: new(1.0), ResetsAt: reset}
	}
	ok := apigen.RelayQuotaWindow{UsedFraction: new(0.1), ResetsAt: in(3)}
	gone := acct("claude", "c", ok)
	gone.Error = new(apigen.RelayQuotaLoginExpired)
	for name, c := range map[string]struct {
		q     apigen.RelayQuota
		model string
		want  apigen.QuotaState
	}{
		"只看给这个模型用的账号":   {relay("auto", nil, acct("claude", "a", full(in(2))), acct("chatgpt", "b", ok)), "claude-opus-5-5", "exhausted"},
		"另一家的还有":        {relay("auto", nil, acct("claude", "a", full(in(2))), acct("chatgpt", "b", ok)), "gpt-6", "available"},
		"对不上的不猜":        {relay("url", nil, acct("claude", "a", full(in(2)))), "claude-opus-5-5", "unknown"},
		"还有一份不知道给谁用":    {relay("auto", nil, acct("claude", "a", full(in(2))), acct("", "Budget", ok)), "claude-opus-5-5", "unknown"},
		"登录过期的不算":       {relay("auto", nil, acct("claude", "a", full(in(2))), gone), "claude-opus-5-5", "exhausted"},
		"只知道用量没有上限的说不准": {relay("auto", nil, acct("claude", "a", apigen.RelayQuotaWindow{Used: new(4.0)})), "claude-opus-5-5", "unknown"},
		"没有读数":          {relay("off", nil), "claude-opus-5-5", "unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			s := New(Config{
				Now:    func() time.Time { return now },
				Models: func(context.Context) ([]Model, error) { return chat("claude-opus-5-5", "gpt-6"), nil },
				Relay: func(context.Context, string, bool) (apigen.RelayQuota, bool, error) {
					return c.q, true, nil
				},
				Logins: func(context.Context, bool) (apigen.ProviderLoginList, error) {
					t.Error("models.yml 里写了同名的，不该看登录的账号")
					return apigen.ProviderLoginList{}, nil
				},
			})
			got, err := s.Status(context.Background(), "p", c.model)
			require.NoError(t, err)
			assert.Equal(t, c.want, got.State)
			if c.want == apigen.QuotaExhausted {
				assert.Equal(t, in(2), got.ResumeAt)
				assert.Equal(t, &apigen.QuotaStatusWindow{Label: "5h", WindowMs: new(5 * hour)}, got.Window)
			}
		})
	}
}

func TestAntigravity(t *testing.T) {
	st := agyapi.Status{Enabled: true, Account: agyapi.Account{State: agyapi.AccountOK},
		Models: []agyapi.Model{{ID: "gemini-3.5-pro"}, {ID: "claude-opus-5"}},
		Quota: &agyapi.Quota{Groups: []agyapi.QuotaGroup{
			{Name: "Gemini models", Buckets: []agyapi.QuotaBucket{{Name: "本周", Window: "7d", RemainingFraction: 0, ResetTime: *in(9)}}},
			{Name: "Claude and GPT", Buckets: []agyapi.QuotaBucket{{Name: "5 小时", Window: "5h", RemainingFraction: 0.4, ResetTime: *in(2)}}},
		}}}
	s := New(Config{Now: func() time.Time { return now }, Antigravity: func(context.Context, bool) (agyapi.Status, error) { return st, nil }})
	got, err := s.Status(context.Background(), "antigravity", "gemini-3.5-pro")
	require.NoError(t, err)
	assert.Equal(t, apigen.QuotaExhausted, got.State)
	assert.Equal(t, 7*24*hour, *got.Window.WindowMs)
	got, err = s.Status(context.Background(), "antigravity", "claude-opus-5")
	require.NoError(t, err)
	assert.Equal(t, apigen.QuotaAvailable, got.State)

	marked := st
	MarkAntigravity(&marked)
	assert.Equal(t, []string{"gemini-3.5-pro"}, marked.Quota.Groups[0].Models)
	assert.Equal(t, []string{"claude-opus-5"}, marked.Quota.Groups[1].Models)
	assert.Nil(t, st.Quota.Groups[0].Models, "不改宿主缓存的那份")
}
