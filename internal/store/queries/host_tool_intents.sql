-- Assistant host tool intents (M40). Written before a side-effecting host tool runs; no FKs.

-- name: InsertHostToolIntent :execrows
INSERT INTO host_tool_intents (id, thread_id, call_key, tool_name, class, summary, boot_id, state, started_at)
VALUES (@id, @thread_id, @call_key, @tool_name, @class, @summary, @boot_id, 'pending', @started_at)
ON CONFLICT (thread_id, call_key) DO NOTHING;

-- name: GetHostToolIntent :one
SELECT * FROM host_tool_intents WHERE thread_id = @thread_id AND call_key = @call_key;

-- name: FinishHostToolIntent :exec
UPDATE host_tool_intents SET state = @state, finished_at = @finished_at, result_hint = @result_hint, result = @result
WHERE id = @id AND state = 'pending';

-- Rows still pending from an earlier orynd process: the call was cut off mid-flight.
-- name: InterruptHostToolIntents :execrows
UPDATE host_tool_intents SET state = 'interrupted' WHERE state = 'pending' AND boot_id <> @boot_id;

-- name: ListUnnoticedHostToolIntents :many
SELECT * FROM host_tool_intents WHERE state = 'interrupted' AND noticed_at IS NULL ORDER BY thread_id, started_at, id;

-- name: MarkHostToolIntentNoticed :exec
UPDATE host_tool_intents SET noticed_at = @noticed_at WHERE id = @id;

-- Tool names of the side-effecting calls a conversation started since @since (promise check).
-- name: ListHostToolIntentNamesSince :many
SELECT tool_name FROM host_tool_intents WHERE thread_id = @thread_id AND started_at >= @since;

-- Retention: every settled row (done, failed, interrupted) older than @before; pending rows belong to the running process.
-- name: TrimHostToolIntents :exec
DELETE FROM host_tool_intents WHERE started_at < @before AND state <> 'pending';
