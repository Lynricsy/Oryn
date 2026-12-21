-- +goose Up
-- MCP OAuth 的手动回调：授权服务器不接受 Oryn 的公网回调（或没配 public_url）时，改用每台服务器专属的
-- loopback 回调（http://127.0.0.1:<端口>/oryn/mcp/oauth/callback/<路由键>），主人把浏览器地址栏的链接粘贴回 Oryn。
-- callback_mode 是主人的选择：auto = 有公网回调用公网、动态注册被拒或没有 public_url 时退到 loopback；manual = 一律 loopback。
ALTER TABLE mcp_oauth_credentials ADD COLUMN callback_mode TEXT NOT NULL DEFAULT 'auto' CHECK (callback_mode IN ('auto','manual'));
-- 每次授权绑定自己的回调方式：manual 的 state 只能经粘贴入口兑换，公开回调入口拒收且不消费。
ALTER TABLE mcp_oauth_states ADD COLUMN manual INTEGER NOT NULL DEFAULT 0;
-- RFC 9207：授权服务器的 issuer；iss_required 为真时（元数据声明 authorization_response_iss_parameter_supported）
-- 回调必须带上一致的 iss，带了 iss 时无论是否声明都要一致。
ALTER TABLE mcp_oauth_states ADD COLUMN issuer TEXT NOT NULL DEFAULT '';
ALTER TABLE mcp_oauth_states ADD COLUMN iss_required INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE mcp_oauth_states DROP COLUMN iss_required;
ALTER TABLE mcp_oauth_states DROP COLUMN issuer;
ALTER TABLE mcp_oauth_states DROP COLUMN manual;
ALTER TABLE mcp_oauth_credentials DROP COLUMN callback_mode;
