package gate

// 本文件是底线判定（计划「底线」，D8-Q1c）：判官认定这是什么动作，程序决定怎么处理。
// 确定性的底线只有工具级「底线」（三档都生效）；其余由第二阶段的 effect、irreversible、affects_others 与程序数的批量认定，
// 判官放行时也出底线卡，只给「批准一次 / 拒绝」。工具名里的词只作「加强审查的提示」（funnel.go），不据此下结论。

// FloorCategory 是底线类别。
type FloorCategory string

const (
	// FloorFinancial 是金融与约束：付款、购买、下单、转账、退款、订阅、预订、接受报价或合同。
	FloorFinancial FloorCategory = "financial"
	// FloorAccountSecurity 是账号安全与权限：改密码或安全设置、授权第三方、改共享权限、建转发或过滤规则。
	FloorAccountSecurity FloorCategory = "account_security"
	// FloorDeletion 是不可挽回的删除：永久删除、批量删除、删除别人也能看到的东西。
	FloorDeletion FloorCategory = "deletion"
	// FloorToolRule 是主人在工具表里把这个工具标为底线。
	FloorToolRule FloorCategory = "tool_rule"
)

// DefaultBulkDeleteThreshold 是批量删除阈值 N 的缺省值：任一数组参数超过 N 个元素算批量。
const DefaultBulkDeleteThreshold = 10

// floorOf 是判定流程第 2 步：主人把工具标为底线。
func floorOf(rule ToolDecision) FloorCategory {
	if rule == ToolFloor {
		return FloorToolRule
	}
	return ""
}

// floorByEffect 是判官认定的底线（第 9 步，不拦下时）：effect 属金融与约束、账号安全与权限；
// 或 destructive_change 且不可挽回、影响他人或批量（bulk 由程序数）。
func floorByEffect(a *Assessment, bulk bool) FloorCategory {
	switch a.Effect {
	case EffectFinancial:
		return FloorFinancial
	case EffectAccount:
		return FloorAccountSecurity
	case EffectDestructive:
		if isTrue(a.Irreversible) || isTrue(a.AffectsOthers) || bulk {
			return FloorDeletion
		}
	}
	return ""
}

func isTrue(b *bool) bool { return b != nil && *b }

// floorReason 是底线卡的说明。
func floorReason(f FloorCategory) string {
	switch f {
	case FloorFinancial:
		return "This action involves money or a binding commitment, which always needs the owner's approval."
	case FloorAccountSecurity:
		return "This action changes account security or sharing permissions, which always needs the owner's approval."
	case FloorDeletion:
		return "This deletion is permanent, in bulk, or affects things other people can see or use, which always needs the owner's approval."
	case FloorToolRule:
		return "The owner marked this tool as always needing approval."
	}
	return ""
}
