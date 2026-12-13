package gate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Caller 是给守门人以外的功能复用的小模型调用入口（M46 房间判官）：模型回落链、AI 数据同意检查、
// 上游解析（经 relayroute 注入凭据）与协议选择都与守门人审查走同一套实现，调用方只管提示词、工具与重试策略。
// 用量与守门人一样不进 usage_records，由调用方自行记录模型与延迟。
type Caller struct {
	cfg Config
}

// NewCaller 构造 Caller。cfg 与守门人的 Config 相同（Now 不用）；Models 通常是读 config.yml 后
// 调 ResolveModels(b, JudgeRole) 之类的回落链。
func NewCaller(cfg Config) *Caller {
	return &Caller{cfg: cfg}
}

// Models 返回模型回落链（按优先级）。没接 Models 或 Upstream、解析失败或链为空时返回包装 ErrModelUnresolved 的错误。
func (c *Caller) Models(ctx context.Context) ([]ModelRef, error) {
	if c.cfg.Models == nil || c.cfg.Upstream == nil {
		return nil, fmt.Errorf("%w: model is not configured", ErrModelUnresolved)
	}
	models, err := c.cfg.Models(ctx)
	if err != nil {
		if errors.Is(err, ErrModelUnresolved) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %v", ErrModelUnresolved, err)
	}
	if len(models) == 0 {
		return nil, ErrModelUnresolved
	}
	return models, nil
}

// CallTool 用模型 m（按 m.Level 写思考参数）在一轮对话里调用 tool，返回工具参数（JSON 对象）：先查 AI 数据同意，
// 再解析上游与协议，单次超时 timeout。错误同 CallToolVia（没有调用工具时包装 ErrNoToolCall）。
func (c *Caller) CallTool(ctx context.Context, m ModelRef, system, user string, tool ToolSpec,
	timeout time.Duration) (json.RawMessage, error) {
	fwd, proto, err := c.cfg.route(ctx, m, "")
	if err != nil {
		return nil, err
	}
	return CallToolVia(ctx, fwd, proto, m.ID, m.Level, system, user, tool, timeout)
}

// route 为模型 m 查同意、解析上游，返回转发器与协议；override 非空时覆盖按协议族选出的协议（评测用）。
// 守门人审查与 Caller 共用这一段。
func (cfg *Config) route(ctx context.Context, m ModelRef, override Protocol) (http.Handler, Protocol, error) {
	if cfg.Upstream == nil {
		return nil, "", fmt.Errorf("%w: model is not configured", ErrModelUnresolved)
	}
	if cfg.Consent != nil {
		if err := cfg.Consent(ctx, m.Provider, m.ID); err != nil {
			return nil, "", fmt.Errorf("AI data consent: %w", err)
		}
	}
	up, err := cfg.Upstream.Upstream(ctx, m.Provider, m.ID)
	if err != nil {
		return nil, "", fmt.Errorf("model upstream: %w", err)
	}
	if override != "" {
		return up.Forward, override, nil
	}
	proto, err := ProtocolOf(up.Family)
	if err != nil {
		return nil, "", err
	}
	return up.Forward, proto, nil
}
