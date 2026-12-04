package gate

import "github.com/Lynricsy/Oryn/internal/mcpprobe"

// PreviewKind 是设置页工具表里一个 MCP 工具的判定预览：只看工具本身（名字、注解、工具级覆盖、模式），不看参数与回合，
// 与 Decide 的确定性部分一致。
type PreviewKind string

const (
	// PreviewDeny 工具级 deny：直接拒绝，并从 tools/list 隐藏。
	PreviewDeny PreviewKind = "deny"
	// PreviewFloor 工具级底线：每次出底线卡，只给「批准一次 / 拒绝」。
	PreviewFloor PreviewKind = "floor"
	// PreviewAsk 工具级 ask，或 ask 档下不免审的工具：每次出卡。
	PreviewAsk PreviewKind = "ask"
	// PreviewAllow 工具级 allow：不经守门人判断直接放行（仍受限额约束）。
	PreviewAllow PreviewKind = "allow"
	// PreviewSkipped 免审漏斗：声明只读、在研究可用清单里、名字是读类或只起草。
	PreviewSkipped PreviewKind = "skipped"
	// PreviewScrutiny 会审查且命中「加强审查的提示」（跳过第一阶段的 low 捷径）。
	PreviewScrutiny PreviewKind = "scrutiny"
	// PreviewReview 会审查。
	PreviewReview PreviewKind = "review"
)

// Preview 返回 MCP 服务器 server 上工具 tool 的判定预览。ann 是缓存里的注解（nil = 取不到，按缺注解处理）；
// researchTool 表示工具在主人勾选的研究可用清单里。
//
// 按 Decide 的顺序取不依赖参数与回合的部分：工具级 deny → 底线 → ask / allow → 免审漏斗（不含「只到主人自己」与
// 10 分钟重试放行，它们看参数与对话）→ ask 档出卡 → 会审查（命中加强审查的提示时为 scrutiny）。
// 限额、被拒冷却、坚持重提与判官认定的底线依赖每次调用，不进预览；allow 档按自动回合预览（主人亲发的回合在 allow 档
// 直接放行）。
func Preview(st Settings, server, tool string, ann *mcpprobe.Annotations, researchTool bool) PreviewKind {
	target := server + "/" + tool
	switch rule := st.rule(SurfaceMCP, target); rule {
	case ToolDeny:
		return PreviewDeny
	case ToolAsk:
		return PreviewAsk
	case ToolAllow:
		return PreviewAllow
	default:
		if floorOf(rule) != "" {
			return PreviewFloor
		}
	}
	words := splitWords(tool)
	// 空参数：没有目标，「只到主人自己」不会命中；参数是合法 JSON，analyze 不会失败
	r := Request{Surface: SurfaceMCP, Target: target, Args: []byte("{}"), Annotations: ann, ResearchTool: researchTool}
	a, err := analyze(st, r, words)
	if err != nil {
		return PreviewReview
	}
	if exempt(st, r, a, words) != "" {
		return PreviewSkipped
	}
	if st.Mode == ModeAsk {
		return PreviewAsk
	}
	if a.scrutiny {
		return PreviewScrutiny
	}
	return PreviewReview
}
