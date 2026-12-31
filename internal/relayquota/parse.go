package relayquota

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	maxAccounts = 32
	maxWindows  = 16
	maxText     = 80
	maxGot      = 40
	// maxIssues 只为界面能看：再多也是同一类错误的重复。
	maxIssues = 20
	// maxTime 是能当作时刻或时长的毫秒数上限（公元 9999 年末）。
	maxTime = 253402300799999
)

// vendors 是约定里认得的厂家；别的写法归到同一家。
var vendors = map[string]string{
	"claude": "claude", "anthropic": "claude", "claude-code": "claude",
	"chatgpt": "chatgpt", "openai": "chatgpt", "codex": "chatgpt",
	"gemini": "gemini", "google": "gemini",
	"antigravity": "antigravity", "stencil": "stencil", "grok": "grok", "kimi": "kimi", "glm": "glm",
}

// contract 按额度约定第 1 版读一份返回。写错的字段只丢它所在的窗口，其余照常；ok 为假表示这不是约定的返回
// （例如别的程序在同一路径上给了别的 JSON），issues 写明差在哪。
func contract(body any) (accounts []apigen.RelayQuotaAccount, issues []apigen.RelayQuotaIssue, ok bool) {
	p := &parser{}
	obj, isObj := body.(map[string]any)
	list, isList := body.([]any)
	at := func(i int) string { return fmt.Sprintf("[%d]", i) }
	switch {
	case isList:
	case isObj && has(obj, "accounts"):
		if v := obj["version"]; v != nil && v != float64(1) {
			p.add(apigen.RelayIssueVersion, "version", v)
			return nil, p.issues, true
		}
		if list, isList = obj["accounts"].([]any); !isList {
			p.add(apigen.RelayIssueNotArray, "accounts", obj["accounts"])
			return nil, p.issues, true
		}
		at = func(i int) string { return fmt.Sprintf("accounts[%d]", i) }
	case isObj && (has(obj, "windows") || has(obj, "name") && has(obj, "error")):
		if v := obj["version"]; v != nil && v != float64(1) {
			p.add(apigen.RelayIssueVersion, "version", v)
			return nil, p.issues, true
		}
		list, at = []any{obj}, func(int) string { return "" }
	case isObj && has(obj, "name"):
		p.add(apigen.RelayIssueMissing, "windows", nil)
		return nil, p.issues, false
	case isObj:
		p.add(apigen.RelayIssueMissing, "accounts", nil)
		return nil, p.issues, false
	default:
		p.add(apigen.RelayIssueNotObject, "", body)
		return nil, p.issues, false
	}
	if len(list) > maxAccounts {
		p.add(apigen.RelayIssueTooMany, strings.TrimSuffix(at(0), "[0]"), nil)
		list = list[:maxAccounts]
	}
	for i, raw := range list {
		if a, ok := p.account(raw, at(i)); ok {
			accounts = append(accounts, a)
		}
	}
	return accounts, p.issues, true
}

func has(m map[string]any, key string) bool { _, ok := m[key]; return ok }

type parser struct{ issues []apigen.RelayQuotaIssue }

func (p *parser) add(code apigen.RelayQuotaIssueCode, path string, got any) {
	if len(p.issues) >= maxIssues {
		return
	}
	is := apigen.RelayQuotaIssue{Code: code, Path: path}
	if got != nil {
		b, _ := json.Marshal(got)
		is.Got = new(cut(clean(string(b)), maxGot))
	}
	p.issues = append(p.issues, is)
}

func (p *parser) account(raw any, at string) (a apigen.RelayQuotaAccount, ok bool) {
	m, ok := raw.(map[string]any)
	if !ok {
		p.add(apigen.RelayIssueNotObject, at, raw)
		return a, false
	}
	path := at
	if at != "" {
		path += "."
	}
	name := p.text(m, "name", path)
	if name == nil {
		if _, isText := m["name"].(string); isText || m["name"] == nil {
			p.add(apigen.RelayIssueMissing, path+"name", nil)
		}
		return a, false
	}
	a = apigen.RelayQuotaAccount{Name: *name, Plan: p.text(m, "plan", path), SeenAt: p.time(m, "seen", path), Windows: []apigen.RelayQuotaWindow{}}
	vendor := ""
	if v := p.text(m, "provider", path); v != nil {
		vendor = vendors[strings.ToLower(*v)]
	}
	if vendor != "" {
		a.Vendor = &vendor
	}
	a.Key = accountKey(vendor, a.Name)
	if e := p.text(m, "error", path); e != nil {
		code := apigen.RelayQuotaUnavailable
		if *e == string(apigen.RelayQuotaLoginExpired) {
			code = apigen.RelayQuotaLoginExpired
		}
		a.Error = &code
	}
	if m["windows"] == nil {
		if a.Error == nil {
			p.add(apigen.RelayIssueMissing, path+"windows", nil)
			return a, false
		}
		return a, true
	}
	list, ok := m["windows"].([]any)
	if !ok {
		p.add(apigen.RelayIssueNotArray, path+"windows", m["windows"])
		return a, false
	}
	if len(list) > maxWindows {
		p.add(apigen.RelayIssueTooMany, path+"windows", nil)
		list = list[:maxWindows]
	}
	for i, raw := range list {
		if w, ok := p.window(raw, fmt.Sprintf("%swindows[%d]", path, i)); ok {
			a.Windows = append(a.Windows, w)
		}
	}
	return a, true
}

func (p *parser) window(raw any, at string) (w apigen.RelayQuotaWindow, ok bool) {
	m, ok := raw.(map[string]any)
	if !ok {
		p.add(apigen.RelayIssueNotObject, at, raw)
		return w, false
	}
	before, path := len(p.issues), at+"."
	used := p.number(m, "used", path, false)
	if m["used"] == nil {
		p.add(apigen.RelayIssueMissing, path+"used", nil)
	}
	of := p.number(m, "of", path, true)
	unit := p.text(m, "unit", path)
	minutes := p.number(m, "minutes", path, true)
	w = apigen.RelayQuotaWindow{Label: p.text(m, "label", path), Model: p.text(m, "model", path), ResetsAt: p.time(m, "resets_at", path)}
	if minutes != nil {
		if *minutes*60_000 > maxTime {
			p.add(apigen.RelayIssueNotNumber, path+"minutes", m["minutes"])
		} else {
			w.WindowMs = new(int64(*minutes * 60_000))
		}
	}
	if used == nil || len(p.issues) > before {
		return w, false
	}
	n := max(0, *used)
	inPercent := unit == nil || *unit == "percent" || *unit == "%"
	switch {
	case of != nil:
		w.UsedFraction = new(n / *of)
	case inPercent:
		if n > 0 && n < 1 {
			p.add(apigen.RelayIssueLooksFraction, path+"used", m["used"])
		}
		w.UsedFraction = new(n / 100)
	}
	if w.UsedFraction == nil || of != nil && (unit == nil || !inPercent) {
		w.Used, w.Limit, w.Unit = &n, of, unit
	}
	return w, true
}

func (p *parser) text(m map[string]any, key, path string) *string {
	v := m[key]
	if v == nil {
		return nil
	}
	s, ok := v.(string)
	if !ok {
		p.add(apigen.RelayIssueNotText, path+key, v)
		return nil
	}
	if s = cut(strings.TrimSpace(clean(s)), maxText); s == "" {
		return nil
	}
	return &s
}

var numberRe = regexp.MustCompile(`^\s*[+-]?(\d+\.?\d*|\.\d+)\s*$`)

func (p *parser) number(m map[string]any, key, path string, positive bool) *float64 {
	v := m[key]
	if v == nil {
		return nil
	}
	n, ok := v.(float64)
	if s, isText := v.(string); isText && numberRe.MatchString(s) {
		var err error
		n, err = strconv.ParseFloat(strings.TrimSpace(s), 64)
		ok = err == nil
	}
	if !ok || math.IsInf(n, 0) || math.IsNaN(n) {
		p.add(apigen.RelayIssueNotNumber, path+key, v)
		return nil
	}
	if positive && n <= 0 {
		p.add(apigen.RelayIssueNotPositive, path+key, v)
		return nil
	}
	return &n
}

var timeRe = regexp.MustCompile(`(?i)^(\d{4}-\d{2}-\d{2})(?:[T ](\d{2}:\d{2})(:\d{2}(?:\.\d+)?)?\s*(Z|[+-]\d{2}:\d{2})?)?$`)

func (p *parser) time(m map[string]any, key, path string) *int64 {
	v := m[key]
	if v == nil {
		return nil
	}
	if ms, ok := moment(v); ok {
		return &ms
	}
	p.add(apigen.RelayIssueNotTime, path+key, v)
	return nil
}

// moment 返回毫秒：数字大于 1e11 是毫秒，其余是 Unix 秒；文字没写时区算 UTC，只有日期算当天零点。
func moment(v any) (int64, bool) {
	if n, ok := v.(float64); ok {
		if n <= 1e11 {
			n *= 1000
		}
		return int64(n), n > 0 && n <= maxTime
	}
	s, _ := v.(string)
	g := timeRe.FindStringSubmatch(strings.TrimSpace(s))
	if g == nil {
		return 0, false
	}
	clock, sec, zone := g[2], g[3], strings.ToUpper(g[4])
	if clock == "" {
		clock = "00:00"
	}
	if sec == "" {
		sec = ":00"
	}
	if zone == "" {
		zone = "Z"
	}
	t, err := time.Parse(time.RFC3339, g[1]+"T"+clock+sec+zone)
	return t.UnixMilli(), err == nil && t.UnixMilli() > 0
}

// accountKey 是绑定用的键：厂家加账号名（不分大小写）。
func accountKey(vendor, name string) string { return vendor + ":" + strings.ToLower(name) }

// clean 去掉控制字符与双向控制符：对方写的文字只当纯文本显示。
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// codexLB 读 codex-lb 的 GET /v1/usage：upstream_limits 是它后面所有账号加起来的上游额度；limits 是站长给这把密钥定的上限，
// 不是订阅额度，不看。ok 为假表示不是 codex-lb。
// 键里不带供应商名，改名后绑定还对得上。
func codexLB(body any, name string) (accounts []apigen.RelayQuotaAccount, ok bool) {
	m, _ := body.(map[string]any)
	list, ok := m["upstream_limits"].([]any)
	if !ok {
		return nil, false
	}
	vendor := "chatgpt"
	a := apigen.RelayQuotaAccount{Key: accountKey(vendor, ""), Name: name, Vendor: &vendor, Windows: []apigen.RelayQuotaWindow{}}
	p := &parser{}
	for _, raw := range list[:min(len(list), maxWindows)] {
		l, _ := raw.(map[string]any)
		used, limit := p.number(l, "current_value", "", false), p.number(l, "max_value", "", true)
		if used == nil || limit == nil {
			continue
		}
		w := apigen.RelayQuotaWindow{
			Label: p.text(l, "limit_window", ""), Model: p.text(l, "model_filter", ""), Unit: p.text(l, "limit_type", ""),
			ResetsAt: p.time(l, "reset_at", ""), Used: used, Limit: limit, UsedFraction: new(max(0, *used) / *limit),
		}
		if w.Label != nil {
			w.WindowMs = spanOf(*w.Label)
		}
		a.Windows = append(a.Windows, w)
	}
	if len(a.Windows) == 0 {
		// 站长关掉了「给密钥看上游额度」，或还没有账号
		return nil, true
	}
	return []apigen.RelayQuotaAccount{a}, true
}

var spanRe = regexp.MustCompile(`^(\d{1,4})([hd])$`)

// spanOf 认「5h」「7d」「monthly」；认不出时 nil。
func spanOf(s string) *int64 {
	if s == "monthly" {
		return new((30 * 24 * time.Hour).Milliseconds())
	}
	g := spanRe.FindStringSubmatch(s)
	if g == nil {
		return nil
	}
	n, _ := strconv.Atoi(g[1])
	unit := time.Hour
	if g[2] == "d" {
		unit = 24 * time.Hour
	}
	return new((time.Duration(n) * unit).Milliseconds())
}
