package coord

import (
	"context"
	"encoding/json"

	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 守门人的 oryn 面（M42 S5）：apiPolicy 里标了 Review 的对外类 write 操作，在 apiOp 通过类判定、目标守卫与限速之后、
// 真正执行之前经 GateReview；ConfirmWhen 命中改走确认卡的不审查（避免双重确认）。oryn 工具只给全局助手，
// Space 协调者没有对外类 oryn 操作。主人在守门人卡上批准后，执行器按 apiConfirmArgs 重放（与确认卡同一路径）。

// CodeGateBlocked 是守门人不放行时（审查拦下、主人禁用了这个操作、被拒冷却、出不了卡、守门人自身故障）oryn 操作的错误码。
const CodeGateBlocked = "gate_blocked"

// initGateOryn 登记 oryn 面的守门人执行器（New 调用）。
func (s *Service) initGateOryn() {
	s.OnGateExec(gate.SurfaceOryn, func(ctx context.Context, rv db.GateReview) (string, error) {
		return s.replayAPICall(ctx, rv.ThreadID, json.RawMessage(rv.Request))
	})
}

// gateOryn 让对外类操作 op 过守门人。run 为真时调用方执行，执行成功后调用 done；为假时把 res 回给 Bot：
// 已出卡或排队（等主人）不算错误，结果形如确认卡的 {status: "awaiting_owner", reviewId, note}；其余不放行算错误。
func (s *Service) gateOryn(ctx context.Context, c toolCtx, op string, args json.RawMessage) (done func(context.Context), res threads.HostToolResult, run bool) {
	gr := s.GateReview(ctx, GateCall{
		ThreadID: c.ThreadID, OwnerTurn: c.OwnerTurn, TurnTag: c.TurnTag, Research: c.Research, Variant: c.Variant,
		Surface: gate.SurfaceOryn, Target: op, Args: args,
		Request: json.RawMessage(jsonText(apiConfirmArgs{Op: op, Args: args})),
	})
	switch gr.Verdict {
	case GateRun:
		return gr.Done, threads.HostToolResult{}, true
	case GateHeld:
		v := map[string]any{"status": "awaiting_owner", "reviewId": gr.ReviewID, "note": gr.Text}
		return nil, threads.HostToolResult{Text: jsonText(v), Details: v}, false
	}
	return nil, failResult(errf(CodeGateBlocked, "%s", gr.Text)), false
}
