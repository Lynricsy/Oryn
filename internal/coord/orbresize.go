package coord

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// onOrbResize 处理 orb 内 agent 的换配置申请：只登记，由主人在网页上批准（internal/threads/resize.go）。省略 type 时只列出可选的配置。
func (s *Service) onOrbResize(ctx context.Context, orbID string, params json.RawMessage) (_ any, err error) {
	var p apigen.LinkCtlOrbResizeParams
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	c, err := s.caller(ctx, orbID, p.ThreadID)
	if err != nil {
		return nil, err
	}
	out, err := s.th.ResizeOptions(ctx, orbID, p.Pressure)
	if err != nil {
		return nil, resizeCtlErr(err)
	}
	// 全自动的线程没有主人在等着答复，不可信线程的理由可能来自外部内容
	auto, err := s.automationThread(ctx, c)
	if err != nil {
		return nil, err
	}
	allowed := !auto && !c.Untrusted
	if p.Type == nil || *p.Type == "" {
		*out.CanRequest = *out.CanRequest && allowed
		return out, nil
	}
	reason := ""
	if p.Reason != nil {
		reason = *p.Reason
	}
	defer func() {
		s.audit(ctx, string(apigen.ActorKindAgent), c.ID, false, string(apigen.ActionResizeOrb), c.ID, "", *p.Type+": "+reason, err)
	}()
	if !allowed {
		return nil, ctlErr(CodeForbidden, "untrusted or automated threads cannot ask for a larger orb")
	}
	if !s.lim.allow(c.ID+"|orb_resize", s.cfg.Now(), orbResizeRules) {
		return nil, ctlErr(CodeRateLimited, "requests to change the orb size are limited to 3 per hour per thread")
	}
	r, err := s.th.RequestResize(ctx, orbID, c.ID, *p.Type, reason)
	if err != nil {
		return nil, resizeCtlErr(err)
	}
	out.Resize = &r
	return out, nil
}

func resizeCtlErr(err error) error {
	var te *threads.Error
	if errors.As(err, &te) {
		if te.Code == "invalid" {
			return ctlErr(CodeInvalid, te.Message)
		}
		return ctlErr(te.Code, te.Message)
	}
	return asCtlErr(err)
}
