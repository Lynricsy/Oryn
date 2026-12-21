package coord

import (
	"context"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/refs"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// ToolOpenInApp 只供全局助手主线请求主人设备打开站内对象。
const ToolOpenInApp = "open_in_app"

func openInAppDef() apigen.OmpFrame {
	return essentialTool(ToolOpenInApp, "Ask the owner's most recently active Oryn device to open an object. Use only when the owner asks to see it. Success means the request was queued, not that the device opened it. If no device is active, send the link with tell_owner instead.", obj{
		"ref": str("An Oryn link: oryn://thread/<id>, oryn://artifact/<id> (optional ?v=N), oryn://item/<number> or oryn://project/<id>."),
	}, "ref")
}

func (s *Service) toolOpenInApp(ctx context.Context, c toolCtx) (any, error) {
	// 专职 Bot 也有主线，不能只检查 main 标志。
	main, err := s.st.Q.GetMainThreadByBot(ctx, bots.PrimaryID)
	if c.Kind != threads.KindAssistant || err != nil || main.ID != c.ThreadID {
		return nil, errf("unknown_tool", "no tool named %q", c.Name)
	}
	var a struct {
		Ref string `json:"ref"`
	}
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	if len(a.Ref) > refs.MaxRefBytes {
		return nil, errf(CodeInvalidTarget, "ref too long")
	}
	ref, ok := refs.Parse(a.Ref)
	if !ok || (ref.Kind != refs.KindThread && ref.Kind != refs.KindProject && ref.Kind != refs.KindArtifact && ref.Kind != refs.KindItem) {
		return nil, errf(CodeInvalidTarget, "expected an Oryn thread, project, artifact or item link")
	}
	if s.refs == nil {
		return nil, errf(CodeCoordinatorUnavailable, "references are not available")
	}
	resolved, err := s.refs.Resolve(ctx, c.ThreadID, []string{a.Ref})
	if err != nil {
		return nil, err
	}
	target := resolved[0]
	if target.Status != apigen.ThreadRefOk {
		return nil, errf(CodeInvalidTarget, "ref unavailable")
	}
	// 接收端可能停在另一条线程，别名必须按发起方展开。保留 artifact 的显式版本。
	if ref.ID != *target.ID {
		a.Ref = refs.Scheme + ref.Kind + "/" + *target.ID
	}
	id := ids.New("uio")
	if s.cfg.OpenInApp == nil || !s.cfg.OpenInApp(a.Ref, id) {
		return nil, errf("no_active_device", "send this link in your reply with tell_owner instead: %s", a.Ref)
	}
	return map[string]any{"id": id, "queued": true}, nil
}
