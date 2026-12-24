package cfgkeep

import (
	"cmp"
	"regexp"
	"strings"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/secrets"
)

// masker 遮住配置文本里的密钥：已知的值与常见格式（redact），以及写在 apiKey、token、password 这类键后面的字面值和形似
// 密钥的长串——用户手写的密钥 Oryn 不认识，只能从写法上猜。
type masker struct{ set *secrets.KnownSet }

// knownRe 是集合里的值遮住之后的样子：id 是值的摘要，展示时换成名字。
var knownRe = regexp.MustCompile(`\[REDACTED:([0-9a-f]{64})\]`)

const handwritten = "[REDACTED]"

// secretKeyRe 匹配「键: 值」「键 = 值」，键名像是放密钥的；值取到行尾或闭合的引号。
var secretKeyRe = regexp.MustCompile(`(?im)((?:^|[\s{,"'\-])[\w.-]*(?:api[_-]?key|secret|token|passw(?:or)?d|authorization|credential|cookie)["']?[ \t]*[:=][ \t]*)(\$\{[^}\n]*\}|"[^"\n]*"|'[^'\n]*'|[^\s"'#,}][^\n,}]*)`)

// harmlessRe 是这些键后面不必遮的值：对密钥的引用、占位符、带下划线的环境变量名、已遮住的值与布尔值。
var harmlessRe = regexp.MustCompile(`^(?:\$\{[^}]*\}|\$?[A-Z][A-Z0-9]*_[A-Z0-9_]*|oryn-(?:ph|managed)-[\w-]+|\[REDACTED:[^\]]*\]|true|false|null|~|)$`)

// mask 返回遮过的文本与遮住的处数。先按值遮：认得出的密钥带着名字，主人知道该换回哪一个。
func (m *masker) mask(s string) (string, int) {
	out := knownRe.ReplaceAllStringFunc(m.set.Redactor.Text(s), func(hit string) string {
		name := m.set.Values[knownRe.FindStringSubmatch(hit)[1]].Name
		return "[REDACTED:" + cmp.Or(name, "retired") + "]"
	})
	n := strings.Count(out, "[REDACTED:") - strings.Count(s, "[REDACTED:")
	out = secretKeyRe.ReplaceAllStringFunc(out, func(hit string) string {
		g := secretKeyRe.FindStringSubmatch(hit)
		val := strings.TrimSpace(g[2])
		if harmlessRe.MatchString(strings.Trim(val, `"'`)) {
			return hit
		}
		n++
		if q := val[:1]; q == `"` || q == "'" {
			return g[1] + q + handwritten + q
		}
		return g[1] + handwritten
	})
	out, more := agentcfg.MaskSecretLike(out, handwritten)
	return out, n + more
}
