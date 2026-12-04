-- +goose Up
-- M43：控制面统一的 MCP OAuth。每个规范化的服务器 URL 一份凭据（实例级，全局层与各项目层共用）；令牌与主人登记的
-- client secret 都以 secrets.Box 加密，只在控制面使用，不进 secrets 表、env 注入或占位符解析。
CREATE TABLE mcp_oauth_credentials (
    id                     TEXT    PRIMARY KEY,                 -- ids.New("mcc")
    server_url             TEXT    NOT NULL UNIQUE,             -- agentcfg.MCPCanonical
    route_key              TEXT    NOT NULL UNIQUE,             -- agentcfg.MCPRouteKey(server_url)
    resource               TEXT,                                -- RFC 8707 resource（元数据给出的，或规范 URL）
    issuer                 TEXT,
    authorization_endpoint TEXT,
    token_endpoint         TEXT,
    revocation_endpoint    TEXT,
    token_auth_method      TEXT    CHECK (token_auth_method IN ('none','client_secret_basic','client_secret_post')),
    client_id              TEXT,
    client_secret_enc      BLOB,                                -- AAD "mcp-oauth/<id>/client_secret"；只由 putMcpOAuthClient 写入
    client_source          TEXT    CHECK (client_source IN ('owner','config','dcr')),
    redirect_uri           TEXT,                                -- DCR 注册时登记的回调（public_url 变了就不再复用）
    scope                  TEXT    NOT NULL DEFAULT '',         -- 实际授予的 scope（空格分隔）
    access_enc             BLOB,                                -- AAD "mcp-oauth/<id>/access"
    refresh_enc            BLOB,                                -- AAD "mcp-oauth/<id>/refresh"
    expires_at             INTEGER,                             -- access token 过期时刻（毫秒）；NULL = 不过期或未知
    status                 TEXT    NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','ok','reauth')),
    connected_at           INTEGER,                             -- 授权代际：每次授权严格递增，刷新不变
    last_error             TEXT,
    created_at             INTEGER NOT NULL,
    updated_at             INTEGER NOT NULL
);

-- 授权的一次性 state（只存哈希）；兑换时核对 client_id 未在授权途中被换掉。
CREATE TABLE mcp_oauth_states (
    state_hash    TEXT    PRIMARY KEY,                          -- ids.Hash(state)
    credential_id TEXT    NOT NULL REFERENCES mcp_oauth_credentials(id) ON DELETE CASCADE,
    verifier_enc  BLOB    NOT NULL,                             -- AAD "mcp-oauth/state/<state_hash>/verifier"
    client_id     TEXT    NOT NULL,
    redirect_uri  TEXT    NOT NULL,
    expires_at    INTEGER NOT NULL
);
CREATE INDEX mcp_oauth_states_expires ON mcp_oauth_states(expires_at);

-- +goose Down
DROP INDEX mcp_oauth_states_expires;
DROP TABLE mcp_oauth_states;
DROP TABLE mcp_oauth_credentials;
