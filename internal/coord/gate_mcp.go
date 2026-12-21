package coord

import (
	"context"
	"strings"

	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/orbs"
)

// MCP 面的守门人（M42 S4）：出站代理把助手的 tools/call 经 orbs.MCPGate 交到这里（server 注入），先核对按 Bot 的访问规则
// （mcp_access.go），回合来源向线程服务现查，再走 GateReview；tools/list 剔除的工具取自工具级 deny 与访问规则
// （MCPAccess）。批准后的重放执行器由 server 登记（OnGateExec(gate.SurfaceMCP)）。

var _ orbs.MCPGate = (*Service)(nil)

// MCPReview 实现 orbs.MCPGate：OwnerTurn / TurnTag / Research / Variant 取对话当前的事实（threads.TurnOrigin，与
// HostToolCall 同名字段同一口径）；对话不在内存里时按自动回合审查。
func (s *Service) MCPReview(ctx context.Context, c orbs.MCPGateCall) egress.MCPVerdict {
	if text, denied := s.mcpBotDenied(ctx, c.ThreadID, c.Server, c.Tool); denied {
		// 不给这个 Bot 的工具不进守门人（不出卡、不计限额）
		return egress.MCPVerdict{Text: text}
	}
	if s.walletLeak(c.ThreadID, "mcp/"+c.Tool, c.Args) {
		// 卡号不进守门人（判官、gate_reviews）也不出代理
		return egress.MCPVerdict{Text: "Not run: " + walletLeakText + "."}
	}
	o, ok := s.th.TurnOrigin(c.ThreadID)
	res := s.GateReview(ctx, GateCall{
		ThreadID: c.ThreadID, OwnerTurn: ok && o.OwnerTurn, TurnTag: o.TurnTag, Research: o.Research, Variant: o.Variant,
		Surface: gate.SurfaceMCP, Target: c.Server + "/" + c.Tool, Args: c.Args, Annotations: c.Annotations,
		ResearchTool: c.ResearchTool, Request: c.Request,
	})
	return egress.MCPVerdict{Run: res.Verdict == GateRun, Text: res.Text, Done: res.Done}
}

// mcpGateDenied 是守门人设置里服务器 server 上工具级 deny 的工具名（键 `<服务器名>/<工具名>`）。
func (s *Service) mcpGateDenied(ctx context.Context, server string) (map[string]bool, error) {
	st, err := ReadGateSettings(ctx, s.st.Q)
	if err != nil {
		return nil, err
	}
	var out map[string]bool
	for _, r := range st.ToolRules {
		tool, ok := strings.CutPrefix(r.Target, server+"/")
		if r.Surface != gate.SurfaceMCP || r.Decision != gate.ToolDeny || !ok || tool == "" {
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[tool] = true
	}
	return out, nil
}

// SetMCPTools 设置 MCP 工具清单与注解缓存（M42：与出站代理共用 orbs.Service.MCPTools，设置页的工具列表经它取）；
// 须在服务对外可用之前调用。没有设置时用 New 里建的独立缓存。
func (s *Service) SetMCPTools(c *orbs.MCPToolCache) { s.mcpTools = c }
