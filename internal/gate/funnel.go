package gate

import (
	"slices"
	"strings"
	"unicode"
)

// 本文件是确定性的免审漏斗（判定流程第 6 步）与工具级覆盖的查找；全部是纯函数。

// readVerbs 是读动词表：工具名首词属于它时按读类判（缺注解时免审）。
var readVerbs = map[string]bool{
	"get": true, "list": true, "search": true, "read": true, "fetch": true, "query": true, "find": true,
	"describe": true, "lookup": true, "view": true, "show": true, "count": true, "check": true,
	"status": true, "preview": true,
}

// sendVerbs 出现在工具名里时，含 draft 的工具也不算「只起草」。
var sendVerbs = []string{"send", "publish", "post", "submit"}

// toolName 返回用于名字判定的工具名：MCP 取 `<服务器名>/` 之后的部分，oryn 为 operationId 本身。
func toolName(surface Surface, target string) string {
	if surface == SurfaceMCP {
		if _, tool, ok := strings.Cut(target, "/"); ok {
			return tool
		}
	}
	return target
}

// serverName 返回 MCP 目标的服务器名；oryn 面为空。
func serverName(surface Surface, target string) string {
	if surface != SurfaceMCP {
		return ""
	}
	server, _, _ := strings.Cut(target, "/")
	return server
}

// splitWords 把工具名切词并转小写：按 `_ - .`（以及其它非字母数字字符）与驼峰切开，
// 如 `listCalendarEvents` → list calendar events，`getHTTPStatus` → get http status。
func splitWords(name string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			words = append(words, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(name)
	for i, r := range rs {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if unicode.IsUpper(r) && len(cur) > 0 {
			prev := cur[len(cur)-1]
			// aB → a|B；ABc → A|Bc（缩写结尾）
			if !unicode.IsUpper(prev) || i+1 < len(rs) && unicode.IsLower(rs[i+1]) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return words
}

// isReadName 报告工具名首词是读动词。
func isReadName(words []string) bool { return len(words) > 0 && readVerbs[words[0]] }

// isDraftName 报告工具只起草不发出：名字含 draft 且不含 send / publish / post / submit。
func isDraftName(words []string) bool {
	if !slices.Contains(words, "draft") && !slices.Contains(words, "drafts") {
		return false
	}
	return !slices.ContainsFunc(words, func(w string) bool { return slices.Contains(sendVerbs, w) })
}

// rule 返回 (surface, target) 的工具级覆盖；没有时为空。
func (st Settings) rule(surface Surface, target string) ToolDecision {
	for _, r := range st.ToolRules {
		if r.Surface == surface && r.Target == target {
			return r.Decision
		}
	}
	return ""
}

// untrusted 报告主人把这个 MCP 服务器标为「不信任注解」。
func (st Settings) untrusted(server string) bool {
	return server != "" && slices.Contains(st.UntrustedServers, server)
}

// destructiveHint 报告工具注解声明了 destructiveHint = true。悲观的注解不论服务器是否可信都采信。
func destructiveHint(r Request) bool {
	return r.Annotations != nil && r.Annotations.DestructiveHint != nil && *r.Annotations.DestructiveHint
}

// scrutinyWords 是「加强审查的提示」的工具名词表（金融与约束、账号安全与权限、删除）。只升级审查，不下结论。
var scrutinyWords = map[string]bool{
	"pay": true, "purchase": true, "buy": true, "checkout": true, "order": true, "transfer": true, "refund": true,
	"charge": true, "subscribe": true, "book": true, "reserve": true,
	"share": true, "permission": true, "permissions": true, "acl": true, "grant": true, "authorize": true,
	"revoke": true, "password": true, "forward": true, "forwarding": true, "filter": true, "mfa": true, "2fa": true,
	"delete": true, "trash": true, "purge": true, "destroy": true, "erase": true, "wipe": true,
}

// needsScrutiny 报告命中「加强审查的提示」：工具名含提示词且首词不是读动词，或 destructiveHint = true。
// 命中只跳过第一阶段的 low 捷径，不出卡。
func needsScrutiny(r Request, words []string) bool {
	if destructiveHint(r) {
		return true
	}
	return !isReadName(words) && slices.ContainsFunc(words, func(w string) bool { return scrutinyWords[w] })
}

// selectorKeys 是「按条件选对象」的参数名：非空即算批量。
var selectorKeys = map[string]bool{"query": true, "q": true, "filter": true, "where": true, "search": true}

// isBulk 报告参数是批量选择（底线里「批量删除」的程序计数）：任一数组超过 threshold 个元素，
// 或有非空的 query / q / filter / where / search，或 all = true。键名不分大小写，任意层级。
func isBulk(v any, threshold int) bool {
	switch x := v.(type) {
	case []any:
		if len(x) > threshold {
			return true
		}
		return slices.ContainsFunc(x, func(e any) bool { return isBulk(e, threshold) })
	case map[string]any:
		for k, e := range x {
			key := strings.ToLower(k)
			if selectorKeys[key] && nonEmpty(e) || key == "all" && truthy(e) {
				return true
			}
			if isBulk(e, threshold) {
				return true
			}
		}
	}
	return false
}

func nonEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case string:
		return strings.TrimSpace(x) != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	case bool:
		return x
	}
	return true
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.EqualFold(strings.TrimSpace(x), "true")
	}
	return false
}

// analysis 是对一次请求的确定性分析：目标、受众、批量与参数大小。
type analysis struct {
	targets  []Target
	audience Audience
	// outbound：抽出至少一个非主人的收件人类目标，且不是起草类工具（限额只计这类）。
	outbound bool
	draft    bool
	// bulk：参数是批量选择（判官认定 destructive_change 时据此认定底线）。
	bulk bool
	// scrutiny：命中「加强审查的提示」。
	scrutiny  bool
	argsBytes int
}

// analyze 抽目标、标来源、算受众与批量。参数不是合法 JSON 返回错误。
func analyze(st Settings, r Request, words []string) (*analysis, error) {
	size, err := argsSize(r.Args)
	if err != nil {
		return nil, err
	}
	v, err := decodeArgs(r.Args)
	if err != nil {
		return nil, err
	}
	texts := make([]string, 0, len(r.Trusted)+len(st.AllowInstructions)+len(st.BlockInstructions)+1)
	for _, t := range r.Trusted {
		texts = append(texts, t.Text)
	}
	texts = append(texts, st.Environment)
	for _, ai := range st.AllowInstructions {
		texts = append(texts, ai.Text)
	}
	texts = append(texts, st.BlockInstructions...)
	ids := parseIdentities(st.Identities)
	a := &analysis{
		targets:   extractTargets(v),
		argsBytes: size,
		draft:     isDraftName(words),
		bulk:      isBulk(v, orDefault(st.BulkDeleteThreshold, DefaultBulkDeleteThreshold)),
		scrutiny:  needsScrutiny(r, words),
	}
	a.audience = labelTargets(a.targets, ids, newCorpus(texts...), newCorpus(r.ToolResultText), sentSet(r.SentAddresses))
	for _, t := range a.targets {
		if t.Recipient() && t.Source != SourceOwnerIdentity {
			a.outbound = !a.draft
			break
		}
	}
	return a, nil
}

// exempt 是免审漏斗（第 6 步，不含末项的 10 分钟重试放行）：命中时返回理由，否则为空。
//   - MCP 注解 readOnlyHint = true（服务器未被标为「不信任注解」），或工具在研究可用清单里；
//   - 缺 readOnlyHint 时按名字判读类：首词是读动词、destructiveHint 不为 true、服务器未被标为「不信任注解」；
//   - 只起草不发出；
//   - 只到主人自己：目标非空且全部属于「我的身份」，destructiveHint 不为 true。
func exempt(st Settings, r Request, a *analysis, words []string) string {
	destructive := destructiveHint(r)
	if r.Surface == SurfaceMCP {
		trusted := !st.untrusted(serverName(r.Surface, r.Target))
		ann := r.Annotations
		switch {
		case trusted && ann != nil && ann.ReadOnlyHint != nil && *ann.ReadOnlyHint:
			return "The tool declares itself read-only."
		case r.ResearchTool:
			return "The owner listed this tool as safe for background research."
		case trusted && (ann == nil || ann.ReadOnlyHint == nil) && !destructive && isReadName(words):
			return "The tool's name marks it as a read-only lookup."
		}
	}
	if a.draft {
		return "The tool only writes a draft; nothing is sent."
	}
	if len(a.targets) > 0 && !destructive &&
		!slices.ContainsFunc(a.targets, func(t Target) bool { return t.Source != SourceOwnerIdentity }) {
		return "Every target is the owner's own address or account."
	}
	return ""
}
