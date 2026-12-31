package relayquota

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// sub2api（github.com/Wei-Shaw/sub2api，对过 0.2.34）的订阅额度只有管理接口给。主人为 Oryn 单建一把受限管理密钥，
// 限定到分组、平台或账号类型，勾上「查看账户」和「读取额度」。Oryn 只用它发 GET，不带 force。
//
// 受限密钥以 adm_sc_ 开头，全权的以 admin- 开头：不是受限的一律不发出去。受限密钥也能设成全权，那种先问一个受限密钥
// 必定被拒的接口认出来；真的读了账号列表就会带回凭据，所以要在读之前认。
// 查不出来的：规则选了「全部分组」，或多勾了别的权限。
const scopedKeyPrefix = "adm_sc_"

// sub2apiVendors 是 sub2api 的平台里有订阅额度的，换成约定里的厂家。
var sub2apiVendors = map[string]string{"anthropic": "claude", "openai": "chatgpt", "gemini": "gemini", "antigravity": "antigravity", "grok": "grok"}

// sub2apiBase 把主人填的地址（可能是从浏览器或供应商地址抄来的）收成根地址。
func sub2apiBase(raw string) (string, error) {
	raw, err := checkURL(raw)
	if err != nil {
		return "", err
	}
	u, _ := url.Parse(raw)
	path, _, _ := strings.Cut(strings.TrimRight(u.Path, "/")+"/", "/admin/")
	path = strings.TrimRight(path, "/")
	for _, tail := range []string{"/v1", "/api"} {
		path = strings.TrimSuffix(path, tail)
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: path}).String(), nil
}

// getter 是 fetch，或带 30 秒缓存的 Service.get。
type getter func(context.Context, string, credential) (answer, *apigen.RelayQuotaError)

// sub2apiGet 问一个管理接口，返回外壳里的 data。
func sub2apiGet(ctx context.Context, get getter, base, key, path string) (map[string]any, answer, *apigen.RelayQuotaError) {
	ans, err := get(ctx, base+"/api/v1/admin"+path, credential{"X-Api-Key", key})
	body, _ := ans.body.(map[string]any)
	if err != nil {
		switch status := val(err.Status); {
		case status == 403 && body["code"] == "FORBIDDEN":
			err = &apigen.RelayQuotaError{Code: apigen.RelayErrMissingPermission, Status: err.Status}
		case status == 403: // 前面的网关、防火墙也会回 403，说明不了密钥的权限
			err = &apigen.RelayQuotaError{Code: apigen.RelayErrUnconfirmed, Status: err.Status}
		case status == 423 && body["code"] == "ADMIN_COMPLIANCE_ACK_REQUIRED":
			err = &apigen.RelayQuotaError{Code: apigen.RelayErrCompliance, Status: err.Status}
		}
		return nil, ans, err
	}
	data, ok := body["data"].(map[string]any)
	if !ok {
		return nil, ans, fail(apigen.RelayErrNotFound)
	}
	return data, ans, nil
}

// confirmScoped 确认这把密钥此刻是受限的，确认不了也算没通过。受限密钥也能随时改成全权，所以存之前和每次读账号之前都要问，
// 而且不用缓存里的答复。
func confirmScoped(ctx context.Context, base, key string) (answer, *apigen.RelayQuotaError) {
	if key == "" {
		return answer{}, fail(apigen.RelayErrNoKey)
	}
	if !strings.HasPrefix(key, scopedKeyPrefix) {
		return answer{}, fail(apigen.RelayErrNotScoped)
	}
	switch _, ans, err := sub2apiGet(ctx, fetch, base, key, "/system/version"); {
	case err == nil:
		return ans, fail(apigen.RelayErrFullAccess)
	case err.Code == apigen.RelayErrMissingPermission:
		return ans, nil
	default:
		return ans, err
	}
}

// sub2api 用受限管理密钥取一次。
func (s *Service) sub2api(ctx context.Context, base, key string) ([]apigen.RelayQuotaAccount, answer, *apigen.RelayQuotaError) {
	if ans, err := confirmScoped(ctx, base, key); err != nil {
		return nil, ans, err
	}
	get := func(path string) (map[string]any, answer, *apigen.RelayQuotaError) {
		return sub2apiGet(ctx, s.get, base, key, path)
	}
	list, ans, err := get(fmt.Sprintf("/accounts?page=1&page_size=%d", 100))
	if err != nil {
		return nil, ans, err
	}
	type row struct {
		id           int64
		name, vendor string
		plan         *string
		account      apigen.RelayQuotaAccount
		err          *apigen.RelayQuotaError
		wait         answer
	}
	var rows []*row
	items, _ := list["items"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		if has(m, "updated_at") {
			return nil, ans, fail(apigen.RelayErrFullAccess) // 只有全权密钥才拿得到完整的账号
		}
		id, _ := m["id"].(float64)
		typ, _ := m["type"].(string)
		platform, _ := m["platform"].(string)
		name, _ := m["name"].(string)
		vendor := sub2apiVendors[platform]
		if id <= 0 || vendor == "" || typ != "oauth" && typ != "setup-token" {
			continue // 按量付费的没有订阅额度
		}
		r := &row{id: int64(id), name: cut(clean(name), maxText), vendor: vendor}
		if c, _ := m["credentials"].(map[string]any); c != nil {
			r.plan = planOf(c["plan_type"])
		}
		if rows = append(rows, r); len(rows) == maxAccounts {
			break
		}
	}
	if len(rows) == 0 {
		return nil, ans, fail(apigen.RelayErrNoAccounts)
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, maxParallel)
	for _, r := range rows {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			var u map[string]any
			u, r.wait, r.err = get(fmt.Sprintf("/accounts/%d/usage", r.id))
			r.account = sub2apiAccount(r.vendor, r.name, r.plan, u)
		})
	}
	wg.Wait()
	out, read := make([]apigen.RelayQuotaAccount, len(rows)), false
	for i, r := range rows {
		out[i] = r.account
		read = read || r.err == nil
		ans.wait = max(ans.wait, r.wait.wait)
	}
	if !read {
		return nil, ans, rows[0].err
	}
	return out, ans, nil
}

func planOf(v any) *string {
	if s, _ := v.(string); s != "" && !strings.EqualFold(s, "unknown") {
		return new(cut(clean(s), maxText))
	}
	return nil
}

// sub2apiAccount 把一个账号的 /usage 换成约定里的账号；u 为 nil 表示没读到。
func sub2apiAccount(vendor, name string, plan *string, u map[string]any) apigen.RelayQuotaAccount {
	a := apigen.RelayQuotaAccount{Key: accountKey(vendor, name), Name: name, Vendor: &vendor, Plan: plan, Windows: []apigen.RelayQuotaWindow{}}
	if again, _ := u["needs_reauth"].(bool); again {
		a.Error = new(apigen.RelayQuotaLoginExpired)
		return a
	}
	if t := planOf(u["subscription_tier"]); t != nil {
		a.Plan = t
	}
	if t, ok := moment(u["updated_at"]); ok {
		a.SeenAt = &t
	}
	const hour = int64(3_600_000)
	add := func(v any, hours int64, model string) {
		m, _ := v.(map[string]any)
		used, ok := m["utilization"].(float64)
		if guess, _ := m["utilization_unknown"].(bool); !ok || guess {
			return
		}
		w := apigen.RelayQuotaWindow{WindowMs: new(hours * hour), UsedFraction: new(max(0, used/100))}
		if t, ok := moment(m["resets_at"]); ok {
			w.ResetsAt = &t
		}
		if model != "" {
			w.Model = &model
		}
		a.Windows = append(a.Windows, w)
	}
	add(u["five_hour"], 5, "")
	add(u["seven_day"], 168, "")
	add(u["seven_day_sonnet"], 168, "Sonnet")
	add(u["seven_day_fable"], 168, "Fable")
	add(u["gemini_shared_daily"], 24, "")
	add(u["gemini_pro_daily"], 24, "Pro")
	add(u["gemini_flash_daily"], 24, "Flash")
	add(u["thirty_day"], 720, "")
	groups, _ := u["antigravity_quota_groups"].([]any)
	for _, g := range groups {
		m, _ := g.(map[string]any)
		scope, _ := m["name"].(string)
		windows, _ := m["windows"].([]any)
		for _, w := range windows {
			if w, _ := w.(map[string]any); w["window"] == "5h" {
				add(w, 5, cut(clean(scope), maxText))
			} else if w["window"] == "weekly" {
				add(w, 168, cut(clean(scope), maxText))
			}
		}
	}
	if len(a.Windows) > maxWindows {
		a.Windows = a.Windows[:maxWindows]
	}
	if failed, _ := u["error"].(string); len(a.Windows) == 0 || failed != "" {
		a.Error = new(apigen.RelayQuotaUnavailable)
	}
	return a
}
