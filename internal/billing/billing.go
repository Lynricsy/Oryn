// Package billing 判断一次模型请求走的是订阅登录还是按量付费的 API key。
//
// 依据只有控制面转发请求时实际使用的凭据，不按模型名或供应商名猜。转发在前、用量入库在后：转发时把结论记在内存里，
// 入库时按请求的开始时间取回；对不上（控制面重启过、期间换过凭据、没经过控制面）一律是 Unknown，不落库。
// 只记结论，不记凭据、账号或地址。
package billing

import (
	"slices"
	"strings"
	"sync"
	"time"
)

// Mode 是一次请求的计费方式。
type Mode string

const (
	// Unknown 表示判断不了。
	Unknown Mode = ""
	// Subscription 表示用主人在 Oryn 里登录的订阅账号，且当时套餐额度没有用满。
	Subscription Mode = "subscription"
	// Metered 表示用 API key 直连供应商自己的按量计费接口。
	Metered Mode = "metered"
)

// meteredKeys 是「供应商自己的按量接口 → 按量 key 的前缀」。只列没有免费档、也不与订阅共用地址的接口；
// 中转站、自定义地址与其余供应商不在表里，结论是 Unknown。
var meteredKeys = map[string]string{
	"api.openai.com":    "sk-",
	"api.anthropic.com": "sk-ant-api", // sk-ant-oat 是订阅账号签发的长期令牌
	"api.deepseek.com":  "sk-",
	"openrouter.ai":     "sk-or-",
	"api.moonshot.cn":   "sk-",
	"api.moonshot.ai":   "sk-",
}

// OfKey 按上游主机与实际注入的 key 判断；key 只用来看前缀。
func OfKey(host, key string) Mode {
	if p := meteredKeys[strings.ToLower(host)]; p != "" && strings.HasPrefix(key, p) {
		return Metered
	}
	return Unknown
}

// quotaFull 是不再断言「订阅内」的用量比例。用满后有的账号会转按量扣费，响应里看不出来；额度读数又有几分钟延迟，
// 所以快用满时就停止断言。
const quotaFull = 0.95

// OfPlan 按订阅账号各个额度窗口的已用比例判断；没有读数时判断不了。
func OfPlan(used []float64) Mode {
	if len(used) == 0 {
		return Unknown
	}
	for _, u := range used {
		if u >= quotaFull {
			return Unknown
		}
	}
	return Subscription
}

const (
	// slack 容许 orb 与控制面的时钟差，以及请求从开始计时到抵达控制面的间隔。
	slack = time.Minute
	// keep 之后没有新请求的记录会清掉。
	keep = 24 * time.Hour
)

type key struct{ orb, provider string }

type seen struct {
	mode        Mode
	since, last time.Time // 这个结论第一次、最后一次出现
	changed     bool      // 之前是别的结论
	inflight    int
	older       []*seen // 换结论时还没结束的那几批
}

// Tracker 记住每台 orb 的每个供应商最近走的是哪种凭据。零值可用。
type Tracker struct {
	mu    sync.Mutex
	m     map[key]*seen
	swept time.Time
	now   func() time.Time // 测试用；nil 时是 time.Now
}

func (t *Tracker) clock() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

// Begin 记下一次转发，返回的函数在响应结束时调用。mode 为 Unknown 时同样要记：它会作废之前的结论。
func (t *Tracker) Begin(orb, provider string, mode Mode) (end func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.clock()
	if now.Sub(t.swept) > time.Hour {
		for k, s := range t.m {
			if s.inflight == 0 && now.Sub(s.last) > keep {
				delete(t.m, k)
			}
		}
		t.swept = now
	}
	k := key{orb, provider}
	s := t.m[k]
	if s == nil || s.mode != mode {
		next := &seen{mode: mode, since: now, changed: s != nil}
		if s != nil {
			next.older = slices.DeleteFunc(append(s.older, s), func(o *seen) bool { return o.inflight == 0 })
		}
		s = next
		if t.m == nil {
			t.m = map[key]*seen{}
		}
		t.m[k] = s
	}
	s.last = now
	s.inflight++
	return sync.OnceFunc(func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		s.inflight--
		s.last = t.clock()
	})
}

// At 取 at 时刻（毫秒）开始的一次请求的计费方式。
func (t *Tracker) At(orb, provider, model string, at int64) Mode {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.m[key{orb, provider}]
	if s == nil || strings.HasSuffix(model, ":free") || model == "openrouter/free" { // OpenRouter 的免费模型、免费路由与付费模型共用一个 key
		return Unknown
	}
	from := s.since.Add(-slack)
	if s.changed {
		from = s.since.Add(slack) // 换凭据前后各一分钟里的请求，分不清走的是哪一个
	}
	ts := time.UnixMilli(at)
	if ts.Before(from) || (s.inflight == 0 && ts.After(s.last.Add(slack))) {
		return Unknown
	}
	// 记的可能是结束时刻：换结论之前开始、之后才结束的请求，结束前后都分不清是哪一批的
	for _, o := range s.older {
		if o.inflight > 0 || ts.Before(o.last.Add(slack)) {
			return Unknown
		}
	}
	return s.mode
}
