package quota

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/apigen"
)

// vendorBrands 是「账号的厂家 → 它管的模型品牌」。Antigravity 与 Stencil 一份额度管几家模型，不能按厂家对，不在表里。
var vendorBrands = map[string]string{
	"claude": "anthropic", "chatgpt": "openai", "gemini": "gemini", "grok": "xai", "kimi": "moonshot", "glm": "zhipu",
}

// Model 是模型目录里的一个模型。
type Model struct {
	Provider, ID string
	Chat         bool
}

// Catalog 是按供应商分好的模型目录。
type Catalog map[string]*providerModels

type providerModels struct {
	ids    []string
	brands []string // 对话模型的厂家，去重
	odd    bool     // 有看不出厂家的对话模型
}

// NewCatalog 整理模型目录。
func NewCatalog(models []Model) Catalog {
	c := Catalog{}
	for _, m := range models {
		p := c[m.Provider]
		if p == nil {
			p = &providerModels{}
			c[m.Provider] = p
		}
		p.ids = append(p.ids, m.ID)
		if !m.Chat {
			continue
		}
		if b := ModelBrand(m.ID); b == "" {
			p.odd = true
		} else if !slices.Contains(p.brands, b) {
			p.brands = append(p.brands, b)
		}
	}
	return c
}

func (c Catalog) of(provider string) *providerModels {
	if p := c[provider]; p != nil {
		return p
	}
	return &providerModels{}
}

func (p *providerModels) where(ok func(id string) bool) []string {
	out := []string{}
	for _, id := range p.ids {
		if ok(id) {
			out = append(out, id)
		}
	}
	return out
}

var scopeSplit = regexp.MustCompile(`\band\b|[,+/]`)

// Covers 报告只算某些模型的窗口（「Opus」「Claude and GPT」「Gemini models」）管不管这个模型；空的范围管所有模型。
func Covers(scope, model string) bool {
	if scope == "" {
		return true
	}
	model = strings.ToLower(model)
	for _, part := range scopeSplit.Split(strings.ToLower(scope), -1) {
		words := strings.FieldsFunc(part, func(r rune) bool { return r == ' ' || r == '-' || r == '\t' })
		words = slices.DeleteFunc(words, func(w string) bool { return w == "model" || w == "models" })
		if len(words) > 0 && !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(model, w) }) {
			return true
		}
	}
	return false
}

// auto 是不用主人动手就能对上的：账号和模型是同一家；或只有一个账号、模型也只有一家。猜不准时返回 nil。
func (p *providerModels) auto(a apigen.RelayQuotaAccount, siblings int) []string {
	if a.Vendor != nil {
		if b := vendorBrands[*a.Vendor]; b != "" && slices.Contains(p.brands, b) {
			return []string{"brand:" + b}
		}
	}
	if siblings == 1 && len(p.brands) == 1 && !p.odd {
		return []string{"brand:" + p.brands[0]}
	}
	return nil
}

// binding 是这个账号现在给哪些模型用；nil 表示对不上。单独地址和 sub2api 可能管着别处的账号，主人没确认过不自动对。
func (p *providerModels) binding(q apigen.RelayQuota, a apigen.RelayQuotaAccount) []string {
	if own, ok := q.Bindings[a.Key]; ok {
		return append([]string{}, own...)
	}
	if q.Mode != apigen.RelayQuotaAuto {
		return nil
	}
	return p.auto(a, len(q.Reading.Accounts))
}

func bound(binding []string, model string) bool {
	brand := ModelBrand(model)
	return slices.ContainsFunc(binding, func(v string) bool {
		return v == "*" || v == "model:"+model || brand != "" && v == "brand:"+brand
	})
}

// MarkRelay 标上每个账号、每个窗口管哪些模型。
func (c Catalog) MarkRelay(q *apigen.RelayQuota) {
	c.MarkReading(q.Provider, &q.Reading)
	p := c.of(q.Provider)
	for i := range q.Reading.Accounts {
		a := &q.Reading.Accounts[i]
		b := p.binding(*q, *a)
		a.Models = p.where(func(id string) bool { return bound(b, id) })
	}
}

// MarkReading 给还没保存的一次读数标上建议的绑定，和窗口管哪些模型。
func (c Catalog) MarkReading(provider string, r *apigen.RelayQuotaReading) {
	p := c.of(provider)
	r.Accounts = slices.Clone(r.Accounts) // 读数和服务里存着的共用底层数组
	for i := range r.Accounts {
		a := &r.Accounts[i]
		a.Auto = p.auto(*a, len(r.Accounts))
		a.Windows = slices.Clone(a.Windows)
		for j := range a.Windows {
			if w := &a.Windows[j]; val(w.Model) != "" {
				w.Models = p.where(func(id string) bool { return Covers(*w.Model, id) })
			}
		}
	}
}

// MarkLogins 给直接登录的账号标上只算某些模型的窗口管哪些模型，和读数是不是旧的。
func (c Catalog) MarkLogins(list *apigen.ProviderLoginList, now time.Time) {
	for _, p := range list.Providers {
		for _, a := range p.Accounts {
			if a.Quota == nil {
				continue
			}
			if Stale(a.Quota.FetchedAt, now) {
				a.Quota.Stale = new(true)
			}
			for i := range a.Quota.Limits {
				if l := &a.Quota.Limits[i]; val(l.Scope) != "" {
					l.Models = c.of(p.Provider).where(func(id string) bool { return Covers(*l.Scope, id) })
				}
			}
		}
	}
}

// agyScope 是一组额度的范围；只有一组时它管所有模型。
func agyScope(q *agyapi.Quota, g agyapi.QuotaGroup) string {
	if len(q.Groups) > 1 {
		return g.Name
	}
	return ""
}

// MarkAntigravity 标上每组额度管哪些模型。
func MarkAntigravity(st *agyapi.Status) {
	if st.Quota == nil {
		return
	}
	q := *st.Quota // 宿主缓存着同一份
	q.Groups = slices.Clone(q.Groups)
	for i := range q.Groups {
		scope := agyScope(st.Quota, q.Groups[i])
		q.Groups[i].Models = []string{}
		for _, m := range st.Models {
			if Covers(scope, m.ID) {
				q.Groups[i].Models = append(q.Groups[i].Models, m.ID)
			}
		}
	}
	st.Quota = &q
}

func val[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}
