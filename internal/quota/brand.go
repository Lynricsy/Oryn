// Package quota 回答「哪份订阅额度给哪些模型用」和「某个模型的额度用完没有、几点恢复」。规则只在这里：网页用控制面标在
// 接口里的结果（MarkRelays、MarkLogins、MarkAntigravity），不自己判断。
package quota

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/Lynricsy/Oryn/schema"
)

type brandRule struct {
	re    *regexp.Regexp
	brand string
}

var brandRules = sync.OnceValue(func() (out struct{ model, vendor []brandRule }) {
	var raw struct{ Model, Vendor [][2]string }
	if err := json.Unmarshal(schema.ModelBrands, &raw); err != nil {
		panic(err)
	}
	compile := func(rows [][2]string) []brandRule {
		rules := make([]brandRule, len(rows))
		for i, r := range rows {
			rules[i] = brandRule{regexp.MustCompile(r[0]), r[1]}
		}
		return rules
	}
	out.model, out.vendor = compile(raw.Model), compile(raw.Vendor)
	return out
})

// ModelBrand 从模型 id 认厂家，认不出返回空。与 web/src/lib/model-brand.ts 的 modelBrand 同一套规则。
func ModelBrand(id string) string {
	var segs []string
	for s := range strings.SplitSeq(strings.ToLower(strings.TrimSpace(id)), "/") {
		if s, _, _ = strings.Cut(s, ":"); s != "" {
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		return ""
	}
	name, vendors := segs[len(segs)-1], segs[:len(segs)-1]
	best, at := "", len(name)+1
	for _, r := range brandRules().model {
		if m := r.re.FindStringIndex(name); m != nil && m[0] < at {
			best, at = r.brand, m[0]
		}
	}
	if best != "" {
		return best
	}
	for _, v := range slices.Backward(vendors) {
		for _, r := range brandRules().vendor {
			if r.re.MatchString(v) {
				return r.brand
			}
		}
	}
	return ""
}
