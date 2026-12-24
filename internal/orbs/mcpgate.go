package orbs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/mcpprobe"
)

// MCP 守门人（M42 S4）：出站代理的 egress.MCPGate 挂钩在这里补上服务器名、注解与研究可用清单后交给注入的 MCPGate
// （coord 实现，server 注入）；主人在卡上批准后由 ReplayMCP 按当时的配置重放。

// mcpReplayTimeout 是一次批准后重放（握手、tools/call、结束会话）的整体时限。
const mcpReplayTimeout = 2 * time.Minute

// MCPGateCall 是交给守门人的一次助手 MCP 工具调用。
type MCPGateCall struct {
	// ThreadID 是按对话签发的 MCP 凭据里的对话。
	ThreadID string
	// Server 是服务器在全局 mcp.json 里的名字；Tool 是工具名；Args 是参数（JSON 对象）。
	Server, Tool string
	Args         json.RawMessage
	// Annotations 是工具自报的注解（经 MCPToolCache）；nil = 取不到。
	Annotations *mcpprobe.Annotations
	// ResearchTool：工具在主人勾选的研究可用清单里（research_settings.mcp_tools）。
	ResearchTool bool
	// Request 是重放所需的请求（MCPReplay 的 JSON）。
	Request json.RawMessage
}

// MCPGate 是 MCP 守门人（M42）：orbs 不依赖 coord，由 server 注入 coord 的实现。
type MCPGate interface {
	// MCPReview 审一次工具调用，同步返回结论。
	MCPReview(ctx context.Context, c MCPGateCall) egress.MCPVerdict
	// MCPAccess 返回对话 threadID（空 = 未归属到对话的旧格式凭据）在服务器 server 上的可见范围：守门人的工具级 deny
	// 与按 Bot 的访问规则；读不到时返回错误。
	MCPAccess(ctx context.Context, threadID, server string) (egress.MCPFilter, error)
}

// SetMCPGate 设置 MCP 守门人；须在服务对外可用之前调用。
func (s *Service) SetMCPGate(g MCPGate) { s.mcpGate = g }

// MCPReplay 是守门人记录里 MCP 工具调用的重放请求（gate_reviews.request）：Route 是当时的路由键（只作记录），
// Server 是服务器名（重放时按它取当前配置），Body 是 tools/call 请求体原文。
type MCPReplay struct {
	Route  string          `json:"route"`
	Server string          `json:"server"`
	Body   json.RawMessage `json:"body"`
}

// mcpGateMissingText 是没有注入守门人时回给 Bot 的说明。
const mcpGateMissingText = "Not run: the action gate is not available, so MCP tool calls cannot be checked. Tell the owner."

// MCPToolCall 实现 egress.MCPGate：补上服务器名、注解（MCPAnnotations）、研究可用清单与重放请求后交给守门人。
func (r egressResolver) MCPToolCall(ctx context.Context, c egress.MCPToolCall) egress.MCPVerdict {
	g := r.s.mcpGate
	if g == nil {
		return egress.MCPVerdict{Text: mcpGateMissingText}
	}
	if c.Route.Name == "" {
		return egress.MCPVerdict{Text: "Not run: the MCP server of this route is not identified. Ask the owner to restart the assistant conversation."}
	}
	ann, _ := r.MCPAnnotations(ctx, c.Key, c.Tool)
	req, err := json.Marshal(MCPReplay{Route: c.Key, Server: c.Route.Name, Body: c.Body})
	if err != nil {
		return egress.MCPVerdict{Text: "Not run: the request could not be recorded."}
	}
	return g.MCPReview(ctx, MCPGateCall{
		ThreadID: c.Caller.ThreadID, Server: c.Route.Name, Tool: c.Tool, Args: c.Args, Annotations: ann,
		ResearchTool: slices.Contains(c.Route.ResearchTools, c.Tool), Request: req,
	})
}

// errMCPGateMissing 表示没有注入守门人，看不了 MCP 可见范围。
var errMCPGateMissing = errors.New("the MCP action gate is not available")

// MCPAccess 实现 egress.MCPGate：没有守门人或路由没有服务器名时报错（出站代理据此不转发，失败关闭）。
func (r egressResolver) MCPAccess(ctx context.Context, caller egress.MCPCaller, server string) (egress.MCPFilter, error) {
	g := r.s.mcpGate
	if g == nil {
		return egress.MCPFilter{}, errMCPGateMissing
	}
	if server == "" {
		return egress.MCPFilter{}, errors.New("the MCP server of this route is not identified")
	}
	threadID := ""
	if caller.Attributed {
		threadID = caller.ThreadID
	}
	return g.MCPAccess(ctx, threadID, server)
}

// ErrMCPServerGone 表示重放时主人已删除或关掉了那个 MCP 服务器（或协调宿主不在）。
var ErrMCPServerGone = errors.New("the MCP server is no longer configured for the assistant")

// ErrMCPToolFailed 表示工具自报失败（isError）；说明在结果文本里。
var ErrMCPToolFailed = errors.New("the tool reported an error")

// ReplayMCP 重放一次主人在卡上批准的 MCP 工具调用（M42 D4）：request 是 MCPReplay；上游地址与凭据按重放时协调宿主的
// 出站策略、以服务器名重新解析（路由键可能已变）。返回结果文本（截断由调用方做）；工具自报失败（isError）时同时返回
// 结果文本与错误。
func (s *Service) ReplayMCP(ctx context.Context, request json.RawMessage) (string, error) {
	var req MCPReplay
	if err := json.Unmarshal(request, &req); err != nil || req.Server == "" {
		return "", errors.New("the recorded MCP request is invalid")
	}
	rt, err := s.coordMCPRoute(ctx, req.Server)
	if err != nil {
		return "", err
	}
	if rt.Headers, err = s.mcpRouteHeaders(ctx, rt); err != nil {
		return "", err
	}
	return CallMCP(ctx, rt, req.Body)
}

// coordMCPRoute 按服务器名取协调宿主出站策略里的 MCP 路由（请求头是配置原样，OAuth 令牌未注入）；没有这个服务器或
// 没有协调宿主时返回 ErrMCPServerGone。
func (s *Service) coordMCPRoute(ctx context.Context, server string) (egress.MCPRoute, error) {
	o, err := s.st.Q.GetCoordinatorOrb(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return egress.MCPRoute{}, ErrMCPServerGone
	}
	if err != nil {
		return egress.MCPRoute{}, fmt.Errorf("读取协调 orb: %w", err)
	}
	pol, err := s.policyFor(o.ID)
	if err != nil {
		return egress.MCPRoute{}, err
	}
	for _, rt := range pol.MCP {
		if rt.Name == server {
			return rt, nil
		}
	}
	return egress.MCPRoute{}, ErrMCPServerGone
}

// mcpRouteHeaders 返回控制面直连服务器 rt 时要带的请求头：OAuth 路由（M43）现取令牌，路由里只有配置的请求头。
func (s *Service) mcpRouteHeaders(ctx context.Context, rt egress.MCPRoute) (map[string]string, error) {
	var auth func(context.Context, string) (string, error)
	if s.mcpAuth != nil {
		auth = s.mcpAuth.AccessToken
	}
	return mcpAuthHeaders(ctx, rt, auth)
}

// CallMCP 以 mcpprobe.CallTool 把 tools/call 请求体 body 发到服务器 rt（独立会话），返回结果文本。
func CallMCP(ctx context.Context, rt egress.MCPRoute, body json.RawMessage) (string, error) {
	var msg struct {
		Params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &msg); err != nil || msg.Params.Name == "" {
		return "", errors.New("the recorded MCP request is invalid")
	}
	ctx, cancel := context.WithTimeout(ctx, mcpReplayTimeout)
	defer cancel()
	res, err := mcpprobe.CallTool(ctx, nil, rt.URL, rt.Headers, msg.Params.Name, msg.Params.Arguments)
	if err != nil {
		return "", err
	}
	text, isErr := mcpResultText(res)
	if isErr {
		return text, ErrMCPToolFailed
	}
	return text, nil
}

// mcpResultText 把 tools/call 的 result 转成给 Bot 看的文本：text 块原文，资源块取其 text 或 uri，其它块（图片、音频）
// 写一行占位；没有 content 时取 structuredContent 或 result 原文。isErr 是 result.isError。
func mcpResultText(res json.RawMessage) (text string, isErr bool) {
	var r struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			URI      string `json:"uri"`
			Resource struct {
				URI  string `json:"uri"`
				Text string `json:"text"`
			} `json:"resource"`
		} `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent"`
		IsError           bool            `json:"isError"`
	}
	if json.Unmarshal(res, &r) != nil {
		return string(res), false
	}
	var parts []string
	for _, c := range r.Content {
		switch {
		case c.Type == "text":
			parts = append(parts, c.Text)
		case c.Type == "resource" && c.Resource.Text != "":
			parts = append(parts, c.Resource.Text)
		case c.Type == "resource":
			parts = append(parts, "[resource "+c.Resource.URI+"]")
		case c.Type == "resource_link":
			parts = append(parts, "[resource "+c.URI+"]")
		default:
			parts = append(parts, "["+c.Type+" content]")
		}
	}
	switch {
	case len(parts) > 0:
		text = strings.Join(parts, "\n")
	case len(r.StructuredContent) > 0 && string(r.StructuredContent) != "null":
		text = string(r.StructuredContent)
	default:
		text = string(res)
	}
	return text, r.IsError
}
