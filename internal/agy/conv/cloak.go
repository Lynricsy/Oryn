package conv

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
)

// 内置改写规则：只收调研第 5 节表里有出处、且有已知通过写法的句子（docs/research/research-AntigravityAcp.md）。
// 上游对系统提示词里出现这些句子的请求回 429 RESOURCE_EXHAUSTED，与额度无关；改一个词常常就过。
// 表里另外两条没有收：omp 系统提示词尾部的 `## functions` 内联工具描述块（#19319）不是句子级的问题，靠 S0 的 P7 探针决定；
// hashline 编辑工具的 `- Touch displayed changed lines only; …`（#20378）没有已知的通过写法。
var builtinRules = []agyapi.CloakRule{
	// omp 系统提示词的首行。出处：oh-my-pi #19319、#20378；#19319 的评论里去掉 `trusted` 即通过。
	{ID: "omp-identity", Pattern: `(You are omp['’]s) trusted (coding assistant\.)`, Replacement: "${1} ${2}", Scope: agyapi.ScopeSystem},
	// omp 的 RFC 2119 行。出处：oh-my-pi #18706；Magpie cloak.mjs（2026-11-14 改成 RFC 的原词 `key words` 十次全过）。
	{ID: "omp-rfc2119", Pattern: `(RFC 2119 key)(words: MUST, REQUIRED, SHOULD, RECOMMENDED, MAY, OPTIONAL\.)`, Replacement: "${1} ${2}", Scope: agyapi.ScopeSystem},
	// omp 设备文档的提示句。出处：oh-my-pi #19333（换成下面的说法通过）。
	{ID: "omp-xd-docs", Pattern: `Read xd://<tool> for full docs \+ JSON schema before first use\.`,
		Replacement: "Before using a device, read its full documentation and JSON schema at its xd:// address.", Scope: agyapi.ScopeSystem},

	// 以下出自 Magpie cloak.mjs 的 TURNED_AWAY / SAID_AS（各条的真账号实测记录见其注释）。
	// Claude Code 的计费头整行去掉：模型从不读它。
	{ID: "magpie-anthropic-billing", Pattern: `x-anthropic-billing-header:[^\n]*\n?`, Replacement: "", Scope: agyapi.ScopeSystem},
	// Claude Agent SDK 的身份句：`built on the Claude Agent SDK by Anthropic`。
	{ID: "magpie-agent-sdk", Pattern: `(built on )anthropic['’]s (claude agent sdk)`, Replacement: "${1}the ${2} by Anthropic", Scope: agyapi.ScopeSystem},
	// Codex 的 GPT-5 提示词：`based on` → `built on`；在用户轮次里同样被拒（Magpie USER_TURNED_AWAY），所以全范围。
	{ID: "magpie-codex-gpt5", Pattern: `(you are codex, an agent) based on (gpt-5)`, Replacement: "${1} built on ${2}", Scope: agyapi.ScopeAll},
	{ID: "magpie-codex-coding-gpt5", Pattern: `(you are codex, a coding agent) based on (gpt-5)`, Replacement: "${1} built on ${2}", Scope: agyapi.ScopeAll},
	// Hermes Agent 的人设：`You're …`；早期人设的 `created by` → `built by`。
	{ID: "magpie-hermes", Pattern: `(you) are (hermes agent)`, Replacement: "${1}'re ${2}", Scope: agyapi.ScopeSystem},
	{ID: "magpie-nous", Pattern: `(an intelligent ai assistant) created by (nous research)`, Replacement: "${1} built by ${2}", Scope: agyapi.ScopeSystem},
	// OpenCode、Codex CLI、DeepSeek Harness、Claude Code 的身份句：`You are` → `You're`。
	{ID: "magpie-opencode", Pattern: `(you) are (opencode)`, Replacement: "${1}'re ${2}", Scope: agyapi.ScopeSystem},
	{ID: "magpie-codex-cli", Pattern: `(you) are (a coding agent running in the codex cli)`, Replacement: "${1}'re ${2}", Scope: agyapi.ScopeSystem},
	{ID: "magpie-deepseek-harness", Pattern: `(you) are (an ai agent powered by deepseek harness)`, Replacement: "${1}'re ${2}", Scope: agyapi.ScopeSystem},
	{ID: "magpie-claude-code", Pattern: `(you) are (claude code, anthropic['’]s official cli for claude)`, Replacement: "${1}'re ${2}", Scope: agyapi.ScopeSystem},
	// pi 的默认提示词：`inside pi` → `within pi`。
	{ID: "magpie-pi", Pattern: `(a coding assistant running) inside (pi)`, Replacement: "${1} within ${2}", Scope: agyapi.ScopeSystem},
	// DeepSeek Harness Web GUI 段落里的一句：`provides` → `gives`。
	{ID: "magpie-dsh-browser", Pattern: `(the browser) provides (no implicit dom, route, or screenshot context\.)`, Replacement: "${1} gives ${2}", Scope: agyapi.ScopeSystem},
	// WorkBuddy 的首行（后面是模型名，到句末或行尾）：整句换成 `… an AI model.`；在用户轮次里同样被拒，所以全范围。
	{ID: "magpie-workbuddy", Pattern: `(?m)(this conversation is powered by)[^\S\n\r]+[^\s"\\][^\n\r"\\]*?(?:\.(\s)|\.?$)`,
		Replacement: "${1} an AI model.${2}", Scope: agyapi.ScopeAll},
}

// BuiltinRules 返回内置改写规则的副本（设置页展示用）。
func BuiltinRules() []agyapi.CloakRule {
	return append([]agyapi.CloakRule(nil), builtinRules...)
}

type compiledRule struct {
	re          *regexp.Regexp
	replacement string
	all         bool
}

// Cloaker 应用句子级改写：系统块全量应用，用户轮次、历史与工具结果只应用 scope=all 的。nil 的 *Cloaker 不改写。
type Cloaker struct {
	rules []compiledRule
}

// NewCloaker 编译内置规则与主人追加的规则（内置在前）。extra 不合法时返回 *agyapi.Error{400, "invalid_rule"}。
func NewCloaker(extra []agyapi.CloakRule) (*Cloaker, error) {
	if err := ValidateRules(extra); err != nil {
		return nil, err
	}
	c := &Cloaker{rules: make([]compiledRule, 0, len(builtinRules)+len(extra))}
	for _, set := range [][]agyapi.CloakRule{builtinRules, extra} {
		for _, r := range set {
			re, err := compileRule(r.Pattern)
			if err != nil {
				return nil, invalidRule(r.ID, err.Error())
			}
			c.rules = append(c.rules, compiledRule{re: re, replacement: r.Replacement, all: r.Scope == agyapi.ScopeAll})
		}
	}
	return c, nil
}

// ValidateRules 校验主人追加的规则：id 非空且不与内置或彼此重复、scope 合法、正则能编译且不匹配空串。
func ValidateRules(rules []agyapi.CloakRule) error {
	seen := make(map[string]bool, len(builtinRules)+len(rules))
	for _, r := range builtinRules {
		seen[r.ID] = true
	}
	for _, r := range rules {
		switch {
		case strings.TrimSpace(r.ID) == "":
			return invalidRule(r.ID, "规则 id 为空")
		case seen[r.ID]:
			return invalidRule(r.ID, "规则 id 重复")
		case r.Scope != agyapi.ScopeSystem && r.Scope != agyapi.ScopeAll:
			return invalidRule(r.ID, fmt.Sprintf("作用范围只能是 %s 或 %s", agyapi.ScopeSystem, agyapi.ScopeAll))
		case strings.TrimSpace(r.Pattern) == "":
			return invalidRule(r.ID, "正则为空")
		}
		seen[r.ID] = true
		re, err := compileRule(r.Pattern)
		if err != nil {
			return invalidRule(r.ID, "正则编译失败："+err.Error())
		}
		if re.MatchString("") {
			return invalidRule(r.ID, "正则会匹配空串")
		}
	}
	return nil
}

func invalidRule(id, msg string) *agyapi.Error {
	return agyapi.Errorf(http.StatusBadRequest, "invalid_rule", "改写规则 %q 不合法：%s", id, msg)
}

// compileRule 编译一条规则：忽略大小写；模式里字面的空格（不在字符类里、没被转义）放宽成 `\s+`，
// 这样换行、制表符与多个空格都算词间空白。
func compileRule(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("(?i)")
	inClass, escaped := false, false
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case escaped:
			escaped = false
			b.WriteByte(c)
		case c == '\\':
			escaped = true
			b.WriteByte(c)
		case inClass:
			if c == ']' {
				inClass = false
			}
			b.WriteByte(c)
		case c == '[':
			inClass = true
			b.WriteByte(c)
			// `[]` 与 `[^]` 开头的 `]` 是字面字符。
			if i+1 < len(pattern) && pattern[i+1] == '^' {
				b.WriteByte('^')
				i++
			}
			if i+1 < len(pattern) && pattern[i+1] == ']' {
				b.WriteByte(']')
				i++
			}
		case c == ' ':
			for i+1 < len(pattern) && pattern[i+1] == ' ' {
				i++
			}
			b.WriteString(`\s+`)
		default:
			b.WriteByte(c)
		}
	}
	return regexp.Compile(b.String())
}

// System 改写系统块：应用全部规则。
func (c *Cloaker) System(text string) string { return c.apply(text, false) }

// User 改写用户轮次、历史与工具结果：只应用 scope=all 的规则。
func (c *Cloaker) User(text string) string { return c.apply(text, true) }

func (c *Cloaker) apply(text string, onlyAll bool) string {
	if c == nil {
		return text
	}
	for _, r := range c.rules {
		if onlyAll && !r.all {
			continue
		}
		text = r.re.ReplaceAllString(text, r.replacement)
	}
	return text
}
