package gate

import "slices"

// thinkingLevels 是 ModelRef.Level 可用的思考档位：omp 的推理深度档位加 off。auto、persistent 是会话层的概念，
// 单次直连调用没有对应。
var thinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// ThinkingLevelSupported 报告 level 是否是 ModelRef.Level 可用的思考档位（off / minimal / low / medium / high / xhigh / max）。
func ThinkingLevelSupported(level string) bool {
	return slices.Contains(thinkingLevels, level)
}

// thinkingBudgets 是按 token 预算控制思考的写法（Anthropic 手动思考的 budget_tokens、Gemini 2.5 的 thinkingBudget）
// 各档位的预算。Anthropic 要求 budget_tokens ≥ 1024。
var thinkingBudgets = map[string]int{
	"minimal": 1024, "low": 2048, "medium": 8192, "high": 16384, "xhigh": 32768, "max": 32768,
}

// thinking 把一种思考写法写进 buildRequest 构造好的请求体。
type thinking func(body map[string]any)

// thinkingVariants 给出档位 level 在协议 p 上的写法，按尝试顺序：上游对前一种回 400 时换下一种（各代模型认的写法不同，
// 控制面不知道模型属于哪一代）。level 为空或不认识时返回 nil：不写思考参数。
//   - OpenAI（chat 的 reasoning_effort、responses 的 reasoning.effort）：off → none，max → xhigh，其余原样。
//   - Anthropic：先 adaptive + output_config.effort（4.6 起；minimal → low），再手动 budget_tokens（4.5 及更早，4.7 起拒绝）。
//     开着思考时不能强制指定工具：tool_choice 改 auto（调用方的系统提示要求调用工具），max_tokens 加上思考预算。
//     off：先 thinking.disabled，被拒（关不掉思考的模型）再省略思考参数，同样用 auto。
//   - Gemini：先 thinkingLevel（3 起；xhigh / max → high），再 thinkingBudget（2.5）。off：先预算 0，再 minimal。
func thinkingVariants(p Protocol, level string) []thinking {
	if !ThinkingLevelSupported(level) {
		return nil
	}
	switch p {
	case ProtocolChat, ProtocolResponses:
		effort := level
		switch level {
		case "off":
			effort = "none"
		case "max":
			effort = "xhigh"
		}
		if p == ProtocolChat {
			return []thinking{func(b map[string]any) { b["reasoning_effort"] = effort }}
		}
		return []thinking{func(b map[string]any) { b["reasoning"] = map[string]any{"effort": effort} }}
	case ProtocolAnthropic:
		if level == "off" {
			return []thinking{
				func(b map[string]any) { b["thinking"] = map[string]any{"type": "disabled"} },
				anthropicAutoTool,
			}
		}
		effort := level
		if level == "minimal" {
			effort = "low"
		}
		budget := thinkingBudgets[level]
		return []thinking{
			func(b map[string]any) {
				b["thinking"] = map[string]any{"type": "adaptive"}
				b["output_config"] = map[string]any{"effort": effort}
				b["max_tokens"] = anthropicMaxTokens + budget
				anthropicAutoTool(b)
			},
			func(b map[string]any) {
				b["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
				b["max_tokens"] = anthropicMaxTokens + budget
				anthropicAutoTool(b)
			},
		}
	case ProtocolGemini:
		if level == "off" {
			return []thinking{geminiThinking("thinkingBudget", 0), geminiThinking("thinkingLevel", "minimal")}
		}
		lv := level
		if level == "xhigh" || level == "max" {
			lv = "high"
		}
		return []thinking{geminiThinking("thinkingLevel", lv), geminiThinking("thinkingBudget", thinkingBudgets[level])}
	}
	return nil
}

// anthropicAutoTool 把强制指定的工具改成 auto（思考开着或可能开着时 Anthropic 只接受 auto / none）。
func anthropicAutoTool(b map[string]any) {
	if _, ok := b["tool_choice"]; ok {
		b["tool_choice"] = map[string]any{"type": "auto"}
	}
}

// geminiThinking 在 generationConfig.thinkingConfig 里写一项。
func geminiThinking(key string, value any) thinking {
	return func(b map[string]any) {
		gc, _ := b["generationConfig"].(map[string]any)
		if gc == nil {
			gc = map[string]any{}
			b["generationConfig"] = gc
		}
		gc["thinkingConfig"] = map[string]any{key: value}
	}
}
