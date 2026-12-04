-- Gate (M42): reviews of a bot's outward actions (MCP tools/call, outward oryn operations) before they run.

-- ---------- settings ----------

-- name: GetGateSettings :one
SELECT * FROM gate_settings WHERE id = 1;

-- Replaces the settings as a whole.
-- name: PutGateSettings :exec
INSERT INTO gate_settings (id, mode, allow_instructions, block_instructions, updated_at)
VALUES (1, @mode, @allow_instructions, @block_instructions, @updated_at)
ON CONFLICT (id) DO UPDATE SET mode = excluded.mode,
    allow_instructions = excluded.allow_instructions, block_instructions = excluded.block_instructions,
    updated_at = excluded.updated_at;

-- ---------- grants ----------

-- Choosing "always allow" again for the same fingerprint keeps the row (id, created_at) and refreshes expiry and summary.
-- name: UpsertGateGrant :one
INSERT INTO gate_grants (id, bot_id, surface, fingerprint, target, summary, created_at, expires_at)
VALUES (@id, @bot_id, @surface, @fingerprint, @target, @summary, @created_at, @expires_at)
ON CONFLICT (bot_id, surface, fingerprint) DO UPDATE SET expires_at = excluded.expires_at, summary = excluded.summary
RETURNING *;

-- name: FindGateGrant :one
SELECT * FROM gate_grants
WHERE bot_id = @bot_id AND surface = @surface AND fingerprint = @fingerprint AND expires_at > @now;

-- Live grants, newest first.
-- name: ListGateGrants :many
SELECT * FROM gate_grants WHERE expires_at > @now ORDER BY created_at DESC, id DESC;

-- name: DeleteGateGrant :execrows
DELETE FROM gate_grants WHERE id = @id;

-- name: DeleteExpiredGateGrants :execrows
DELETE FROM gate_grants WHERE expires_at <= @now;

-- name: CountGateGrants :one
SELECT COUNT(*) FROM gate_grants;

-- ---------- reviews ----------

-- name: InsertGateReview :exec
INSERT INTO gate_reviews (id, bot_id, thread_id, surface, target, fingerprint, request, verdict, outcome, reason,
                          confirmation_id, owner_turn, created_at, decided_at)
VALUES (@id, @bot_id, @thread_id, @surface, @target, @fingerprint, @request, sqlc.narg(verdict), @outcome, @reason,
        sqlc.narg(confirmation_id), @owner_turn, @created_at, sqlc.narg(decided_at));

-- name: GetGateReview :one
SELECT * FROM gate_reviews WHERE id = @id;

-- Compare-and-set from @expected_outcome; 0 rows = already moved elsewhere. A NULL reason keeps the stored one.
-- name: SetGateReviewOutcome :execrows
UPDATE gate_reviews SET outcome = @outcome, reason = COALESCE(sqlc.narg(reason), reason),
    decided_at = CAST(@decided_at AS INTEGER)
WHERE id = @id AND outcome = @expected_outcome;

-- Shows the card: compare-and-set from @expected_outcome (queued, or the outcome the review was inserted with) to carded.
-- name: SetGateReviewCard :execrows
UPDATE gate_reviews SET outcome = 'carded', confirmation_id = CAST(@confirmation_id AS TEXT)
WHERE id = @id AND outcome = @expected_outcome;

-- Head of a bot's card queue.
-- name: NextQueuedGateReview :one
SELECT * FROM gate_reviews WHERE bot_id = @bot_id AND outcome = 'queued' ORDER BY created_at, id LIMIT 1;

-- name: HasCardedGateReview :one
SELECT CAST(EXISTS (SELECT 1 FROM gate_reviews WHERE bot_id = @bot_id AND outcome = 'carded') AS BOOLEAN) AS carded;

-- name: GetGateReviewByConfirmation :one
SELECT * FROM gate_reviews WHERE confirmation_id = CAST(@confirmation_id AS TEXT);

-- Newest first, before an optional (created_at, id) cursor; surface, outcome and thread filters are optional.
-- name: ListGateReviews :many
SELECT * FROM gate_reviews
WHERE (CAST(sqlc.narg(surface) AS TEXT) IS NULL OR surface = CAST(sqlc.narg(surface) AS TEXT))
  AND (CAST(sqlc.narg(outcome) AS TEXT) IS NULL OR outcome = CAST(sqlc.narg(outcome) AS TEXT))
  AND (CAST(sqlc.narg(thread_id) AS TEXT) IS NULL OR thread_id = CAST(sqlc.narg(thread_id) AS TEXT))
  AND (CAST(sqlc.narg(before_at) AS INTEGER) IS NULL OR created_at < CAST(sqlc.narg(before_at) AS INTEGER)
       OR (created_at = CAST(sqlc.narg(before_at) AS INTEGER) AND id < CAST(sqlc.narg(before_id) AS TEXT)))
ORDER BY created_at DESC, id DESC
LIMIT @limit;
