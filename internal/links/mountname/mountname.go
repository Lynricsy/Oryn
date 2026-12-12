// Package mountname 是关联仓库挂载名的规则（M53）：控制面（internal/links、internal/orbs）与 orbd 共用，
// 不依赖 store，orbd 引用它不会把控制面的包带进去。
package mountname

import (
	"regexp"
	"strconv"
	"strings"
)

// MaxLen 是挂载名的最大长度。
const MaxLen = 40

var re = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

// Valid 报告 s 是否是合法挂载名：^[a-z0-9][a-z0-9._-]{0,39}$。
func Valid(s string) bool { return re.MatchString(s) }

// EnvKey 是挂载名对应的环境变量名：ORYN_LINKED_ + 大写后把非 [A-Z0-9] 的字符换成 _。
func EnvKey(mount string) string {
	var b strings.Builder
	b.WriteString("ORYN_LINKED_")
	for _, r := range strings.ToUpper(mount) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// FromRepo 由仓库地址（https、scp 式 git@host:owner/repo.git 等）的最后一段生成挂载名候选：去掉 .git 后按 Sanitize 处理。
func FromRepo(repoURL string) string {
	s := strings.TrimRight(strings.TrimSpace(repoURL), "/")
	s = strings.TrimSuffix(s, ".git")
	if i := strings.LastIndexAny(s, "/:"); i >= 0 {
		s = s[i+1:]
	}
	return Sanitize(s)
}

// Sanitize 把任意文本变成挂载名：转小写、非法字符换成 -、去掉开头的非字母数字、截到 40 字符；结果为空时为 repo。
func Sanitize(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.TrimLeftFunc(b.String(), func(r rune) bool { return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')) })
	if len(out) > MaxLen {
		out = out[:MaxLen]
	}
	if out == "" {
		return "repo"
	}
	return out
}

// Unique 返回 base 本身，或与 taken（已有挂载名或其环境变量名冲突即算占用）冲突时依次试 base-2、base-3……；
// 加后缀时把 base 截短，保证总长不超过 40。
func Unique(base string, taken func(name string) bool) string {
	if !taken(base) {
		return base
	}
	for i := 2; ; i++ {
		suffix := "-" + strconv.Itoa(i)
		b := base
		if len(b)+len(suffix) > MaxLen {
			b = b[:MaxLen-len(suffix)]
		}
		if name := b + suffix; !taken(name) {
			return name
		}
	}
}
