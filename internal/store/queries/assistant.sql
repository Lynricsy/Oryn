-- M19: global assistant settings, confirmations, the main conversation inbox and the assistant's computer.

-- ---------- settings ----------

-- name: GetAssistantSettings :one
SELECT * FROM assistant_settings WHERE id = 1;

-- name: UpsertAssistantSettings :exec
INSERT INTO assistant_settings (id, web_access, disabled_mcp, computer_provider, computer_orb_type, model, thinking_level, system_prompt, turn_titles, updated_at)
VALUES (1, @web_access, @disabled_mcp, sqlc.narg(computer_provider), sqlc.narg(computer_orb_type), sqlc.narg(model), sqlc.narg(thinking_level), @system_prompt, @turn_titles, @updated_at)
ON CONFLICT (id) DO UPDATE SET
    web_access = excluded.web_access, disabled_mcp = excluded.disabled_mcp,
    computer_provider = excluded.computer_provider, computer_orb_type = excluded.computer_orb_type,
    model = excluded.model, thinking_level = excluded.thinking_level,
    system_prompt = excluded.system_prompt, turn_titles = excluded.turn_titles,
    updated_at = excluded.updated_at;

-- name: SetAssistantComputerTools :exec
INSERT INTO assistant_settings (id, computer_tools, computer_tools_version, updated_at)
VALUES (1, sqlc.narg(computer_tools), sqlc.narg(computer_tools_version), @updated_at)
ON CONFLICT (id) DO UPDATE SET
    computer_tools = excluded.computer_tools, computer_tools_version = excluded.computer_tools_version;

-- ---------- confirmations ----------

-- name: InsertAssistantConfirmation :exec
INSERT INTO assistant_confirmations (id, thread_id, action, target, summary, params, state, created_at)
VALUES (@id, @thread_id, @action, @target, @summary, @params, 'pending', @created_at);

-- name: GetAssistantConfirmation :one
SELECT * FROM assistant_confirmations WHERE id = @id;

-- name: CountPendingAssistantConfirmations :one
SELECT COUNT(*) FROM assistant_confirmations WHERE thread_id = @thread_id AND state = 'pending';

-- name: ListPendingAssistantConfirmations :many
SELECT * FROM assistant_confirmations WHERE state = 'pending' ORDER BY created_at, id;

-- name: ListPendingAPIConfirmationsForTarget :many
SELECT * FROM assistant_confirmations WHERE state = 'pending' AND action = 'api_call' AND target = @target;

-- name: ListExpiredAssistantConfirmations :many
SELECT * FROM assistant_confirmations WHERE state = 'pending' AND created_at < @before ORDER BY created_at, id;

-- Compare-and-set from pending; 0 rows = already decided elsewhere.
-- name: DecideAssistantConfirmation :execrows
UPDATE assistant_confirmations SET state = @state, error = sqlc.narg(error), decided_at = @decided_at
WHERE id = @id AND state = 'pending';

-- Records the outcome after an approved action ran (approved -> failed keeps decided_at).
-- name: SetAssistantConfirmationResult :exec
UPDATE assistant_confirmations SET state = @state, error = sqlc.narg(error) WHERE id = @id;

-- ---------- inbox ----------

-- restricted = 1: the finding came from outside content and only goes to the restricted main agent (M26).
-- bot_id (M44): whose main conversation gets it; NULL = the primary bot.
-- name: InsertAssistantInbox :exec
INSERT INTO assistant_inbox (id, kind, source_id, source_name, thread_id, outcome, body, error, created_at, restricted, bot_id,
                             proactive)
VALUES (@id, @kind, @source_id, @source_name, @thread_id, @outcome, @body, sqlc.narg(error), @created_at, @restricted,
        sqlc.narg(bot_id), @proactive);

-- name: ListPendingAssistantInbox :many
SELECT * FROM assistant_inbox WHERE delivered_at IS NULL ORDER BY created_at, id LIMIT @lim;

-- M44: one bot's pending rows (NULL bot_id = the primary bot).
-- name: ListPendingAssistantInboxForBot :many
SELECT * FROM assistant_inbox
WHERE delivered_at IS NULL AND COALESCE(bot_id, (SELECT b.id FROM bots b WHERE b.is_primary = 1)) = CAST(@bot_id AS TEXT)
  AND assistant_inbox.created_at >= @since AND assistant_inbox.created_at < @until
ORDER BY created_at, id LIMIT @lim;

-- M44: the bots that have pending rows (NULL bot_id = the primary bot).
-- name: ListPendingAssistantInboxBots :many
SELECT DISTINCT CAST(COALESCE(bot_id, (SELECT b.id FROM bots b WHERE b.is_primary = 1)) AS TEXT) AS bot
FROM assistant_inbox WHERE delivered_at IS NULL ORDER BY bot;

-- name: MarkAssistantInboxDelivered :exec
UPDATE assistant_inbox SET delivered_at = @delivered_at WHERE id = @id;

-- The limited turn that read them was cut off by a restart: hand them over again. A recap that was already posted stays.
-- name: RequeueRestrictedInbox :execrows
UPDATE assistant_inbox SET delivered_at = NULL
WHERE restricted = 1 AND assistant_inbox.delivered_at >= @since
  AND COALESCE(bot_id, (SELECT b.id FROM bots b WHERE b.is_primary = 1)) = CAST(@bot_id AS TEXT)
  AND (kind <> 'recap' OR EXISTS (SELECT 1 FROM bot_recap_runs AS r WHERE r.id = assistant_inbox.source_id AND r.status = 'queued'));

-- Only recap rows expire: their body is an instruction for that day's turn. Everything else waits until it is delivered.
-- name: DeleteStaleRecapInbox :many
DELETE FROM assistant_inbox WHERE delivered_at IS NULL AND kind = 'recap' AND created_at < @before RETURNING *;

-- name: CountLateAssistantInbox :many
SELECT kind, COUNT(*) AS n, CAST(MIN(created_at) AS INTEGER) AS oldest FROM assistant_inbox
WHERE delivered_at IS NULL AND kind <> 'recap' AND created_at < @before GROUP BY kind ORDER BY kind;

-- name: DeleteDeliveredAssistantInbox :execrows
DELETE FROM assistant_inbox WHERE delivered_at IS NOT NULL AND delivered_at < @before;

-- ---------- singletons ----------

-- name: GetMainThread :one
SELECT * FROM threads WHERE main = 1;

-- The main conversation of one bot (M44: at most one per bot, threads_main).
-- name: GetMainThreadByBot :one
SELECT * FROM threads WHERE main = 1 AND bot_id = CAST(@bot_id AS TEXT);

-- Every main conversation (one per bot), oldest first.
-- name: ListMainThreads :many
SELECT * FROM threads WHERE main = 1 ORDER BY created_at, id;

-- The bot an assistant conversation belongs to; NULL for other kinds (and for rows from before 0106 without a primary bot).
-- name: GetThreadBotID :one
SELECT bot_id FROM threads WHERE id = @id;

-- The shared assistant computer (computer_bot_id IS NULL), used by bots bound to "shared".
-- name: GetComputerOrb :one
SELECT * FROM orbs WHERE computer = 1 AND computer_bot_id IS NULL AND deleted_at IS NULL ORDER BY created_at DESC LIMIT 1;

-- A bot's own computer (M44: computer_binding names an orb of its own).
-- name: GetComputerOrbForBot :one
SELECT * FROM orbs
WHERE computer = 1 AND computer_bot_id = CAST(@bot_id AS TEXT) AND deleted_at IS NULL ORDER BY created_at DESC LIMIT 1;

-- True when the run thread was created by a schedule or GitHub trigger that hands its results to the assistant.
-- name: IsThreadHandedToAssistant :one
SELECT CAST(EXISTS (
    SELECT 1 FROM threads t JOIN schedules s ON s.id = t.schedule_id
    WHERE t.id = @thread_id AND s.hand_to_assistant = 1
) OR EXISTS (
    SELECT 1 FROM thread_issues ti JOIN github_triggers g ON g.id = COALESCE(ti.rule_id, ti.trigger_id)
    WHERE ti.thread_id = @thread_id AND g.hand_to_assistant = 1
) AS BOOLEAN) AS handed;
