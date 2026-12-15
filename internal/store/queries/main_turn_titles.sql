-- Main-conversation turn titles: a small model titles each finished turn of a bot's main conversation (timeline in the side panel).

-- name: ClaimMainTurnTitle :execrows
-- Claim a turn that has no row yet (0 rows = someone already claimed or titled it).
INSERT INTO main_turn_titles (thread_id, turn_entry_id, bot_id, turn_at, status, attempted_at, updated_at)
VALUES (@thread_id, @turn_entry_id, @bot_id, @turn_at, 'pending', @attempted_at, @attempted_at)
ON CONFLICT (thread_id, turn_entry_id) DO NOTHING;

-- name: ReclaimMainTurnTitle :execrows
-- Claim a failed or stuck turn again, only when its last attempt was before retry_before (0 rows = not due).
UPDATE main_turn_titles SET status = 'pending', attempted_at = @attempted_at, updated_at = @attempted_at
WHERE thread_id = @thread_id AND turn_entry_id = @turn_entry_id AND status != 'ok' AND attempted_at < @retry_before;

-- name: FinishMainTurnTitle :exec
UPDATE main_turn_titles SET status = @status, title = @title, summary = @summary, model = @model,
    latency_ms = @latency_ms, updated_at = @updated_at
WHERE thread_id = @thread_id AND turn_entry_id = @turn_entry_id;

-- name: CountMainTurnTitleAttemptsSince :one
SELECT COUNT(*) FROM main_turn_titles WHERE bot_id = @bot_id AND attempted_at >= @since;

-- name: ListMainTurnTitleStates :many
-- Existing rows of one main conversation (picking backfill candidates).
SELECT turn_entry_id, status, attempted_at FROM main_turn_titles WHERE thread_id = ?;

-- name: ListMainTurnTitles :many
-- Generated titles of one main conversation, newest turn first (cursor: turn_at and turn_entry_id of the last row).
SELECT * FROM main_turn_titles
WHERE thread_id = @thread_id AND status = 'ok'
  AND (CAST(sqlc.narg(before_at) AS INTEGER) IS NULL OR turn_at < CAST(sqlc.narg(before_at) AS INTEGER)
       OR (turn_at = CAST(sqlc.narg(before_at) AS INTEGER) AND turn_entry_id < CAST(sqlc.narg(before_id) AS TEXT)))
ORDER BY turn_at DESC, turn_entry_id DESC
LIMIT @limit;
