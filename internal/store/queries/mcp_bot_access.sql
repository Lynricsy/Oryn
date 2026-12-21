-- name: ListMCPBotAccess :many
SELECT * FROM mcp_bot_access ORDER BY server, tool;

-- name: ListMCPBotAccessByServer :many
SELECT * FROM mcp_bot_access WHERE server = @server ORDER BY tool;

-- name: DeleteMCPBotAccessByServer :exec
DELETE FROM mcp_bot_access WHERE server = @server;

-- name: InsertMCPBotAccess :exec
INSERT INTO mcp_bot_access (server, tool, bots, updated_at) VALUES (@server, @tool, @bots, @updated_at);
