package coord

import (
	"context"
	"encoding/json"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/rules"
)

// SetRules 设置项目规矩服务；须在服务对外可用之前调用。
func (s *Service) SetRules(r *rules.Service) { s.rules = r }

// onRulesGet 处理 rules.get：调用方须是发起 link 的 orb（含 runner）上的工作线程，只回管得着它的规矩正文。
func (s *Service) onRulesGet(ctx context.Context, orbID string, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlRulesGetParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, ctlErr(link.CodeInvalidParams, err.Error())
	}
	t, err := s.caller(ctx, orbID, p.ThreadID)
	if err != nil {
		return nil, err
	}
	if s.rules == nil {
		return nil, ctlErr(link.CodeMethodNotFound, "project rules are not configured")
	}
	list, err := s.rules.ForThread(ctx, t)
	if err != nil {
		return nil, err
	}
	return apigen.LinkCtlRulesGetResult{Rules: list}, nil
}
