package relayquota

import (
	"cmp"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	claudePrefix = "Anthropic-Ratelimit-Unified-"
	codexPrefix  = "X-Codex-"
	// litePrefix 是 LiteLLM 转发上游响应头时加在前面的。
	litePrefix = "Llm_provider-"
	// orgHeader 说明这次用的是哪个组织（账号）。
	orgHeader = "Anthropic-Organization-Id"
	// sameReset 是同一个窗口的重置时刻允许的误差：超过就是换了账号。
	sameReset = 10 * time.Minute
	// mixedFor 是最近一次分不清之后多久才重新相信这些响应头。
	mixedFor = 24 * time.Hour
	// staleHeaders 是一个账号的响应头多久没再出现就不列了。
	staleHeaders = 7 * 24 * time.Hour
)

// seen 是一次响应里带的额度。
type seen struct {
	vendor, org, plan string
	at                int64
	windows           []apigen.RelayQuotaWindow
}

// observed 是一个供应商从响应头里认出的各个账号。
type observed struct {
	accounts []seen
	mixedAt  int64
	savedAt  int64 // 上次落库
	pending  bool  // 已排了落库
}

var claudeRe = regexp.MustCompile(`^Anthropic-Ratelimit-Unified-(\d{1,3}[hd])(?:_([A-Za-z]+))?-Utilization$`)

// fromHeaders 读一次模型响应里的订阅额度；没有时 ok 为假。
func fromHeaders(h http.Header, now time.Time) (s seen, ok bool) {
	get := func(name string) string {
		if v := h.Get(name); v != "" {
			return v
		}
		return h.Get(litePrefix + name)
	}
	num := func(name string) *float64 {
		n, err := strconv.ParseFloat(strings.TrimSpace(get(name)), 64)
		if err != nil || n < 0 || n > maxTime {
			return nil
		}
		return &n
	}
	reset := func(name string) *int64 {
		if n := num(name); n != nil {
			if ms, ok := moment(*n); ok {
				return &ms
			}
		}
		return nil
	}
	s.at = now.UnixMilli()
	for k := range h {
		// 键已是规范写法；LiteLLM 的前缀后面不会再规范化
		name := http.CanonicalHeaderKey(strings.TrimPrefix(k, litePrefix))
		g := claudeRe.FindStringSubmatch(name)
		if g == nil {
			continue
		}
		used := num(name)
		if used == nil {
			continue
		}
		span := strings.ToLower(g[1])
		w := apigen.RelayQuotaWindow{Label: &span, WindowMs: spanOf(span), UsedFraction: used, ResetsAt: reset(strings.TrimSuffix(name, "Utilization") + "Reset")}
		if g[2] != "" {
			w.Model = new(strings.ToUpper(g[2][:1]) + strings.ToLower(g[2][1:]))
		}
		s.windows = append(s.windows, w)
	}
	if len(s.windows) > 0 {
		s.vendor, s.org = "claude", cut(clean(get(orgHeader)), maxText)
		sortWindows(s.windows)
		return s, true
	}
	for _, part := range []string{"Primary-", "Secondary-"} {
		used, minutes := num(codexPrefix+part+"Used-Percent"), num(codexPrefix+part+"Window-Minutes")
		if used == nil || minutes == nil || *minutes <= 0 || *minutes > 1e7 {
			continue
		}
		w := apigen.RelayQuotaWindow{WindowMs: new(int64(*minutes * 60_000)), UsedFraction: new(*used / 100), ResetsAt: reset(codexPrefix + part + "Reset-At")}
		if w.ResetsAt == nil {
			if after := num(codexPrefix + part + "Reset-After-Seconds"); after != nil && *after < 1e9 {
				w.ResetsAt = new(s.at + int64(*after*1000))
			}
		}
		s.windows = append(s.windows, w)
	}
	if len(s.windows) == 0 {
		return s, false
	}
	s.vendor, s.plan = "chatgpt", cut(clean(get(codexPrefix+"Plan-Type")), maxText)
	sortWindows(s.windows)
	return s, true
}

// add 并入一次读数。带组织编号的按账号分开；没带的只能当同一个账号，重置时刻对不上就说明后面不止一个。
func (o *observed) add(s seen) {
	for i := range o.accounts {
		a := &o.accounts[i]
		if a.vendor != s.vendor || a.org != s.org {
			continue
		}
		if s.org == "" && conflicts(a.windows, s.windows, s.at) {
			o.mixedAt = s.at
		}
		if s.plan == "" {
			s.plan = a.plan
		}
		*a = s
		return
	}
	if len(o.accounts) < maxAccounts {
		o.accounts = append(o.accounts, s)
	}
}

// conflicts 报告同一个还没重置的窗口前后两次说了不同的重置时刻。没用过的窗口从第一次使用才开始计时，不算。
func conflicts(old, now []apigen.RelayQuotaWindow, at int64) bool {
	for _, a := range old {
		for _, b := range now {
			if *a.WindowMs != *b.WindowMs || str(a.Model) != str(b.Model) || a.ResetsAt == nil || b.ResetsAt == nil {
				continue
			}
			d := *a.ResetsAt - *b.ResetsAt
			if *a.ResetsAt > at && *a.UsedFraction > 0 && *b.UsedFraction > 0 && max(d, -d) > sameReset.Milliseconds() {
				return true
			}
		}
	}
	return false
}

// reading 是给页面看的样子；没有读数时 ok 为假。
func (o *observed) reading(provider string, now time.Time) (r apigen.RelayQuotaReading, ok bool) {
	r = apigen.RelayQuotaReading{Source: apigen.RelayQuotaHeaders, Accounts: []apigen.RelayQuotaAccount{}, Issues: []apigen.RelayQuotaIssue{}}
	ms := now.UnixMilli()
	var live []seen
	for _, a := range o.accounts {
		if ms-a.at < staleHeaders.Milliseconds() {
			live = append(live, a)
		}
	}
	if len(live) == 0 {
		return r, false
	}
	for _, a := range live {
		r.ReadAt = new(max(a.at, val(r.ReadAt)))
	}
	if o.mixedAt > 0 && ms-o.mixedAt < mixedFor.Milliseconds() {
		r.Issues = append(r.Issues, apigen.RelayQuotaIssue{Code: apigen.RelayIssueMixedAccounts})
		return r, true
	}
	for _, a := range live {
		name := provider
		if len(live) > 1 && a.org != "" {
			name += " · " + strings.ToValidUTF8(a.org[:min(len(a.org), 6)], "")
		}
		acc := apigen.RelayQuotaAccount{Key: accountKey(a.vendor, cmp.Or(a.org, provider)), Name: name, Vendor: &a.vendor, SeenAt: &a.at, Windows: a.windows}
		if a.plan != "" {
			r0, size := utf8.DecodeRuneInString(a.plan)
			acc.Plan = new(string(unicode.ToUpper(r0)) + a.plan[size:])
		}
		r.Accounts = append(r.Accounts, acc)
	}
	return r, true
}
