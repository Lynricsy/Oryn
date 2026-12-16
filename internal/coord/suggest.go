package coord

import (
	"context"
	"errors"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/patrol"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// Bot 自己提建议卡（P4）：主线专属的 suggest_action 把一条建议交给巡视服务（internal/patrol 的 Propose）写进
// bot_suggestions（kind = bot），之后与规则建议一样出现在「需要你」，主人点「开始」才投回主线（suggestion.go）。
// 业务上限（每 24 小时、同时 open、同键被挡）在 patrol.Propose；这里只做主线校验与失控保护。受限主线不放行
// （restrictedMainTools 里没有它）。

// ToolSuggestAction 是主线专属的建议工具。
const ToolSuggestAction = "suggest_action"

// Suggester 是 Bot 自己提建议的入口（server 注入 *patrol.Service）。
type Suggester interface {
	Propose(ctx context.Context, botID string, p patrol.Proposal) (apigen.BotSuggestion, error)
	// ProposeRecap 写出一次每日回顾的建议卡（M54，kind = recap），返回与 ps 同下标的建议 id（没写出的为空串）。
	ProposeRecap(ctx context.Context, botID string, ps []patrol.RecapProposal) ([]string, error)
}

// SetPatrol 设置巡视服务；nil 时 suggest_action 不可用。
func (s *Service) SetPatrol(p Suggester) { s.patrol = p }

func suggestActionDef() apigen.OmpFrame {
	return essentialTool(ToolSuggestAction, `Propose something worth doing that the owner did not ask for and that can wait. It becomes a card under "Needs you" with Start and Dismiss. Nothing happens until the owner presses Start; then ask comes back to you as the request. Use tell_owner instead when it cannot wait or the owner asked for it. Refused when the owner already handled the same suggestion, when 3 are waiting, or past the daily limit.`, obj{
		"title": str("One line the owner reads first (at most 80 characters): what you propose, no ids."),
		"why":   str("Why it is worth doing now, in one or two sentences (at most 400 characters)."),
		"ask":   str("The full request you will receive when the owner presses Start (at most 2000 characters): what to do and where to stop for approval."),
		"link":  str("Optional: a work item as /items/<n>, or an https URL the card links to."),
	}, "title", "why", "ask")
}

// toolSuggestAction 是主线的 suggest_action。不写审计行：建议卡本身就是主人看得到的记录。
func (s *Service) toolSuggestAction(ctx context.Context, c toolCtx) threads.HostToolResult {
	if c.Kind != threads.KindAssistant || !s.isMain(ctx, c.ThreadID) || s.patrol == nil {
		return failResult(errf("unknown_tool", "no tool named %q", c.Name))
	}
	var a struct {
		Title string `json:"title"`
		Why   string `json:"why"`
		Ask   string `json:"ask"`
		Link  string `json:"link"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return failResult(err)
	}
	if !s.lim.allow(c.ThreadID+"|suggest", s.cfg.Now(), suggestRules) {
		return failResult(errf(CodeRateLimited, "too many suggestions; slow down"))
	}
	out, err := s.patrol.Propose(ctx, s.threadBotID(ctx, c.ThreadID), patrol.Proposal{Title: a.Title, Why: a.Why, Ask: a.Ask, Link: a.Link})
	if err != nil {
		var pe *patrol.Error
		if errors.As(err, &pe) {
			return failResult(errf(pe.Code, "%s", pe.Message))
		}
		return failResult(err)
	}
	details := map[string]any{"ok": true, "suggestionId": out.ID, "expiresAt": out.ExpiresAt}
	return threads.HostToolResult{Text: jsonText(details), Details: details}
}
