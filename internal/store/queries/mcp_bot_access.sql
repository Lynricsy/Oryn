-- name: ListMCPBotAccess :many
SELECT * FROM mcp_bot_access ORDER BY server, tool;

-- name: ListMCPBotAccessByServer :many
SELECT * FROM mcp_bot_access WHERE server = @server ORDER BY tool;

-- name: DeleteMCPBotAccessByServer :exec
DELETE FROM mcp_bot_access WHERE server = @server;

-- name: InsertMCPBotAccess :exec
INSERT INTO mcp_bot_access (server, tool, bots, updated_at) VALUES (@server, @tool, @bots, @updated_at);

-- Unarchived assistant conversations of the given bots (include_primary also takes rows without a bot_id, which belong to the primary bot): the ones to reconnect
-- after a bot's MCP access changed.
-- The slice comes last: written before @include_primary, the expanded plain `?` would take its number (?2 = the second bot id).
-- name: ListAssistantThreadIDsByBots :many
SELECT id FROM threads
WHERE kind = 'assistant' AND archived_at IS NULL
  AND ((bot_id IS NULL AND CAST(@include_primary AS BOOLEAN)) OR bot_id IN (sqlc.slice('bots')));
