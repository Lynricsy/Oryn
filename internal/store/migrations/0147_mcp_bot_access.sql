-- +goose Up
-- 按 Bot 的 MCP 访问：全局 mcp.json 里的服务器（tool = ''）或其中某个工具只给名单里的 Bot。没有行 = 所有 Bot 可用；
-- 工具行优先于服务器行。bots 是 Bot id 的 JSON 数组（可为空 = 没有 Bot 可用）。只管协调宿主上的 Bots；普通线程用不用
-- 这个服务器看 mcp.json 的 botsOnly 标记。规则按服务器名与工具名记，改名后失效。
CREATE TABLE mcp_bot_access (
    server     TEXT    NOT NULL,
    tool       TEXT    NOT NULL DEFAULT '',
    bots       TEXT    NOT NULL DEFAULT '[]',
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (server, tool)
);

-- +goose Down
DROP TABLE mcp_bot_access;
