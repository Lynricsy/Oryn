-- Gate (M42): reviews of a bot's outward actions (MCP tools/call, outward oryn operations) before they run.

-- ---------- settings ----------

-- name: GetGateSettings :one
SELECT * FROM gate_settings WHERE id = 1;

-- Replaces the settings as a whole. The account-wide caps (M44) are optional: NULL keeps the stored value (the column
-- default when there is none), so callers that predate them leave them alone.
-- name: PutGateSettings :exec
INSERT INTO gate_settings (id, mode, tool_rules, untrusted_servers, quota_hourly, quota_new_recipients_daily,
                           quota_per_message, bulk_delete_threshold, identities, environment, allow_instructions,
                           block_instructions, quota_total_hourly, quota_total_new_recipients_daily, updated_at)
VALUES (1, @mode, @tool_rules, @untrusted_servers, @quota_hourly, @quota_new_recipients_daily,
        @quota_per_message, @bulk_delete_threshold, @identities, @environment, @allow_instructions,
        @block_instructions,
        COALESCE(CAST(sqlc.narg(quota_total_hourly) AS INTEGER),
                 (SELECT g.quota_total_hourly FROM gate_settings g WHERE g.id = 1), 300),
        COALESCE(CAST(sqlc.narg(quota_total_new_recipients_daily) AS INTEGER),
                 (SELECT g.quota_total_new_recipients_daily FROM gate_settings g WHERE g.id = 1), 100),
        @updated_at)
ON CONFLICT (id) DO UPDATE SET mode = excluded.mode, tool_rules = excluded.tool_rules,
    untrusted_servers = excluded.untrusted_servers, quota_hourly = excluded.quota_hourly,
    quota_new_recipients_daily = excluded.quota_new_recipients_daily, quota_per_message = excluded.quota_per_message,
    bulk_delete_threshold = excluded.bulk_delete_threshold,
    identities = excluded.identities, environment = excluded.environment,
    allow_instructions = excluded.allow_instructions, block_instructions = excluded.block_instructions,
    quota_total_hourly = excluded.quota_total_hourly,
    quota_total_new_recipients_daily = excluded.quota_total_new_recipients_daily,
    updated_at = excluded.updated_at;

-- Only the allow instructions ("approve and remember" appends without touching the rest).
-- name: SetGateAllowInstructions :exec
UPDATE gate_settings SET allow_instructions = @allow_instructions, updated_at = @updated_at WHERE id = 1;

-- ---------- recipients ----------

-- A recipient already on record keeps its first_sent_at.
-- name: InsertGateRecipient :exec
INSERT INTO gate_recipients (bot_id, address, first_sent_at) VALUES (@bot_id, @address, @first_sent_at)
ON CONFLICT (bot_id, address) DO NOTHING;

-- Which of @addresses the bot has already sent to.
-- name: ListGateRecipients :many
SELECT address FROM gate_recipients WHERE bot_id = @bot_id AND address IN (sqlc.slice(addresses)) ORDER BY address;

-- name: CountNewRecipientsSince :one
SELECT COUNT(*) FROM gate_recipients WHERE bot_id = @bot_id AND first_sent_at >= @since;

-- All bots together, for the account-wide daily cap (M44). A recipient new to two bots counts for each.
-- name: CountNewRecipientsSinceAll :one
SELECT COUNT(*) FROM gate_recipients WHERE first_sent_at >= @since;

-- ---------- reviews ----------

-- name: InsertGateReview :exec
INSERT INTO gate_reviews (id, bot_id, thread_id, surface, target, fingerprint, request, verdict, path, stage, latency_ms,
                          model, recipients, new_recipients, authorized_by, schedule_id, outcome, reason, card,
                          confirmation_id, owner_turn, created_at, decided_at)
VALUES (@id, @bot_id, @thread_id, @surface, @target, @fingerprint, @request, sqlc.narg(verdict), @path, @stage, @latency_ms,
        @model, @recipients, @new_recipients, @authorized_by, sqlc.narg(schedule_id), @outcome, @reason, @card,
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

-- Whether the thread has a gate card showing (the review then skips the quick first stage).
-- name: HasCardedGateReviewInThread :one
SELECT CAST(EXISTS (SELECT 1 FROM gate_reviews WHERE thread_id = @thread_id AND outcome = 'carded') AS BOOLEAN) AS carded;

-- Bots with cards waiting in the queue (startup lights each queue's head when nothing of that bot is showing).
-- name: ListGateQueueBots :many
SELECT DISTINCT bot_id FROM gate_reviews WHERE outcome = 'queued' ORDER BY bot_id;

-- name: GetGateReviewByConfirmation :one
SELECT * FROM gate_reviews WHERE confirmation_id = CAST(@confirmation_id AS TEXT);

-- The schedule's card that is still waiting (queued or carded), if any: one pending card per schedule.
-- name: PendingGateReviewForSchedule :one
SELECT * FROM gate_reviews
WHERE schedule_id = CAST(@schedule_id AS TEXT) AND outcome IN ('queued', 'carded')
ORDER BY created_at, id LIMIT 1;

-- Newest review of the same action in the thread since @since whose outcome is one of @outcomes
-- (retry allowance, insisting after a block, cooldown after the owner denied).
-- name: LastGateReviewByFingerprint :one
SELECT * FROM gate_reviews
WHERE thread_id = @thread_id AND fingerprint = @fingerprint AND created_at >= @since
  AND outcome IN (sqlc.slice(outcomes))
ORDER BY created_at DESC, id DESC LIMIT 1;

-- Outward messages the bot has let through (or that wait on a card) since @since, for the hourly quota.
-- name: CountOutboundSince :one
SELECT COUNT(*) FROM gate_reviews
WHERE bot_id = @bot_id AND recipients > 0 AND created_at >= @since
  AND outcome IN ('allowed', 'skipped', 'queued', 'carded', 'approved');

-- All bots together, for the account-wide hourly cap (M44).
-- name: CountOutboundSinceAll :one
SELECT COUNT(*) FROM gate_reviews
WHERE recipients > 0 AND created_at >= @since
  AND outcome IN ('allowed', 'skipped', 'queued', 'carded', 'approved');

-- Counts per path and outcome since @since, for the settings page's 7-day summary.
-- name: GateReviewStats :many
SELECT path, outcome, stage, COUNT(*) AS n, CAST(COALESCE(SUM(latency_ms), 0) AS INTEGER) AS latency_ms
FROM gate_reviews WHERE created_at >= @since
GROUP BY path, outcome, stage ORDER BY path, outcome, stage;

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

-- Counts per path, outcome and stage in [@since, @until), for the settings page's per-day buckets.
-- name: GateReviewStatsBetween :many
SELECT path, outcome, stage, COUNT(*) AS n, CAST(COALESCE(SUM(latency_ms), 0) AS INTEGER) AS latency_ms
FROM gate_reviews WHERE created_at >= @since AND created_at < @until
GROUP BY path, outcome, stage ORDER BY path, outcome, stage;

-- ---------- sealed requests ----------

-- The encrypted original of a request that waits on a card and carries secrets. A trigger deletes it as soon as the
-- review leaves queued / carded.
-- name: InsertGateSealedRequest :exec
INSERT INTO gate_sealed_requests (review_id, thread_id, sealed, expires_at)
VALUES (@review_id, @thread_id, @sealed, @expires_at);

-- name: GetGateSealedRequest :one
SELECT * FROM gate_sealed_requests WHERE review_id = @review_id;

-- name: DeleteExpiredGateSealedRequests :execrows
DELETE FROM gate_sealed_requests WHERE expires_at <= @now;
