-- M54: daily recap (internal/recap). Per-bot settings live on bots (recap_*); every recap is a bot_recap_runs row.
-- Ownership follows M48 / patrol: work threads by origin_bot_id, schedules by COALESCE(bot_id, 'bot_primary') with the
-- same predicate as ListAttentionSchedules, work items by bot_id.

-- name: GetBotRecap :one
SELECT id, is_primary, archived_at, recap_enabled, recap_minute, recap_days, recap_tz, recap_next_at
FROM bots WHERE id = @id;

-- name: SetBotRecap :execrows
UPDATE bots SET recap_enabled = @recap_enabled, recap_minute = @recap_minute, recap_days = @recap_days, recap_tz = @recap_tz,
    recap_next_at = sqlc.narg(recap_next_at)
WHERE id = @id;

-- name: SetBotRecapNext :exec
UPDATE bots SET recap_next_at = sqlc.narg(recap_next_at) WHERE id = @id;

-- name: ListDueRecapBots :many
SELECT id, is_primary, archived_at, recap_enabled, recap_minute, recap_days, recap_tz, recap_next_at
FROM bots
WHERE recap_enabled = 1 AND archived_at IS NULL AND recap_next_at IS NOT NULL AND recap_next_at <= @now
ORDER BY recap_next_at, id;

-- Bots whose latest scheduled recap failed on a model error between since and before and was not retried yet. Any newer
-- run (a retry, a manual recap) cancels the retry, except a manual press that was skipped because the failing one was
-- still being written.
-- name: ListRecapRetryBots :many
SELECT b.id, b.is_primary, b.archived_at, b.recap_enabled, b.recap_minute, b.recap_days, b.recap_tz, b.recap_next_at
FROM bots b JOIN bot_recap_runs r ON r.bot_id = b.id
WHERE b.recap_enabled = 1 AND b.archived_at IS NULL
  AND r.trigger = 'schedule' AND r.status = 'failed' AND r.reason = 'turn_error'
  AND r.finished_at > @since AND r.finished_at <= @before
  AND NOT EXISTS (
    SELECT 1 FROM bot_recap_runs n
    WHERE n.bot_id = r.bot_id AND n.created_at > r.created_at AND NOT (n.trigger = 'manual' AND n.status = 'skipped'))
ORDER BY b.id;

-- name: InsertRecapRun :exec
INSERT INTO bot_recap_runs (id, bot_id, trigger, window_start, window_end, status, reason, facts_bytes, refs, created_at,
                            finished_at)
VALUES (@id, @bot_id, @trigger, @window_start, @window_end, @status, @reason, @facts_bytes, @refs, @created_at,
        sqlc.narg(finished_at));

-- name: GetRecapRun :one
SELECT * FROM bot_recap_runs WHERE id = @id;

-- name: ListRecapRuns :many
SELECT * FROM bot_recap_runs WHERE bot_id = @bot_id ORDER BY created_at DESC, id DESC LIMIT @lim;

-- The end of the window covered by the bot's latest delivered recap (0 rows = none yet).
-- name: LastDeliveredRecapEnd :one
SELECT window_end FROM bot_recap_runs WHERE bot_id = @bot_id AND status = 'delivered'
ORDER BY window_end DESC LIMIT 1;

-- Where the bot's earliest failed recap started (0 = none).
-- name: FirstFailedRecapStart :one
SELECT CAST(COALESCE(MIN(window_start), 0) AS INTEGER) AS at FROM bot_recap_runs WHERE bot_id = @bot_id AND status = 'failed';

-- name: CountQueuedRecapRuns :one
SELECT COUNT(*) FROM bot_recap_runs WHERE bot_id = @bot_id AND status = 'queued';

-- Only from queued, only once.
-- name: FinishRecapRun :execrows
UPDATE bot_recap_runs SET status = @status, reason = @reason, finished_at = @finished_at
WHERE id = @id AND status = 'queued';

-- Only from queued, only once.
-- name: DeliverRecapRun :execrows
UPDATE bot_recap_runs SET status = 'delivered', content = @content, main_message_id = @main_message_id,
    delivered_at = @delivered_at, finished_at = @delivered_at
WHERE id = @id AND status = 'queued';

-- Latest delivered recaps of a bot, newest first (auto-stop looks at their seen_at).
-- name: ListDeliveredRecapRuns :many
SELECT id, seen_at, delivered_at FROM bot_recap_runs WHERE bot_id = @bot_id AND status = 'delivered'
ORDER BY delivered_at DESC, id DESC LIMIT @lim;

-- The owner looked at the bot's main conversation: every delivered recap not seen yet is seen now.
-- name: MarkRecapRunsSeen :execrows
UPDATE bot_recap_runs SET seen_at = @seen_at
WHERE bot_id = @bot_id AND status = 'delivered' AND seen_at IS NULL AND delivered_at <= @seen_at;

-- Recaps still queued long after they were made: the delivery or its turn check was lost (restart, dropped inbox row).
-- name: LoseStaleRecapRuns :many
UPDATE bot_recap_runs SET status = 'failed', reason = 'lost', finished_at = @now
WHERE status = 'queued' AND created_at < @before
RETURNING id, bot_id;

-- name: TrimRecapRuns :exec
DELETE FROM bot_recap_runs WHERE created_at < @before;

-- A newer recap replaces the open suggestions left by older ones.
-- name: ExpireRecapSuggestions :execrows
UPDATE bot_suggestions SET status = 'expired', resolved_at = @resolved_at
WHERE bot_id = @bot_id AND kind = 'recap' AND status = 'open';

-- ---- facts (window = [@since, @until)) ----

-- Titled turns of the bot's main conversation in the window, oldest first, without the turns that wrote earlier recaps.
-- name: ListRecapTurns :many
SELECT t.turn_at, t.title, t.summary
FROM main_turn_titles t
WHERE t.bot_id = @bot_id AND t.status = 'ok' AND t.turn_at >= @since AND t.turn_at < @until
  AND NOT EXISTS (
    SELECT 1 FROM bot_recap_runs r
    WHERE r.bot_id = t.bot_id AND r.status = 'delivered' AND t.turn_at >= r.window_end AND t.turn_at <= r.delivered_at)
ORDER BY t.turn_at, t.turn_entry_id
LIMIT @lim;

-- What the bot told the owner in the window (used when no turn has a title), without earlier recaps and
-- the notes that one could not be written.
-- name: ListRecapSaid :many
SELECT m.text, m.created_at
FROM main_messages m
WHERE m.bot_id = @bot_id AND m.created_at >= @since AND m.created_at < @until
  AND NOT EXISTS (SELECT 1 FROM bot_recap_runs r WHERE r.main_message_id = m.id OR r.id = m.anchor_entry_id)
ORDER BY m.created_at, m.id
LIMIT @lim;

-- Work threads the bot sent out that were created, moved, shipped, archived or talked in during the window.
-- name: ListRecapThreads :many
SELECT w.id, w.title, w.state, w.created_at, w.state_changed_at, w.last_message_at, w.shipped_at, w.archived_at
FROM threads w
WHERE w.kind = 'work' AND w.origin_bot_id = CAST(@bot_id AS TEXT) AND w.hidden = 0
  AND ((w.created_at >= @since AND w.created_at < @until)
       OR (w.state_changed_at >= @since AND w.state_changed_at < @until)
       OR (w.last_message_at >= @since AND w.last_message_at < @until)
       OR (w.shipped_at >= @since AND w.shipped_at < @until)
       OR (w.archived_at >= @since AND w.archived_at < @until))
ORDER BY COALESCE(w.last_message_at, w.state_changed_at, w.created_at) DESC, w.id
LIMIT @lim;

-- The primary bot's recap also covers every other work thread active in the window, in two groups: unassigned = 1 lists
-- threads no bot sent out (the owner's own, their sub-threads, automations without a bot); unassigned = 0 lists threads
-- other bots sent out, with the bot's display name. Both carry the project name ('' = no project).
-- name: ListRecapOtherThreads :many
SELECT w.id, w.title, w.state, w.created_at, w.state_changed_at, w.last_message_at, w.shipped_at, w.archived_at,
       CAST(COALESCE(b.name, b.short_id, w.origin_bot_id, '') AS TEXT) AS bot_name,
       CAST(COALESCE(p.name, '') AS TEXT) AS project_name
FROM threads w
LEFT JOIN bots b ON b.id = w.origin_bot_id
LEFT JOIN projects p ON p.id = w.project_id
WHERE w.kind = 'work' AND w.hidden = 0
  AND CASE WHEN CAST(@unassigned AS INTEGER) = 1 THEN w.origin_bot_id IS NULL
           ELSE w.origin_bot_id IS NOT NULL AND w.origin_bot_id != CAST(@bot_id AS TEXT) END
  AND ((w.created_at >= @since AND w.created_at < @until)
       OR (w.state_changed_at >= @since AND w.state_changed_at < @until)
       OR (w.last_message_at >= @since AND w.last_message_at < @until)
       OR (w.shipped_at >= @since AND w.shipped_at < @until)
       OR (w.archived_at >= @since AND w.archived_at < @until))
ORDER BY COALESCE(w.last_message_at, w.state_changed_at, w.created_at) DESC, w.id
LIMIT @lim;

-- Per-project counts of every thread ListRecapOtherThreads(unassigned = 1) would match, without its limit: the recap
-- details stop at a limit, these totals do not.
-- name: ListRecapOwnerProjects :many
SELECT CAST(COALESCE(p.name, '') AS TEXT) AS project_name, w.state,
       CAST(COUNT(*) AS INTEGER) AS threads,
       CAST(COALESCE(SUM(CASE WHEN w.created_at >= @since AND w.created_at < @until THEN 1 ELSE 0 END), 0) AS INTEGER) AS created,
       CAST(COALESCE(SUM(CASE WHEN w.shipped_at >= @since AND w.shipped_at < @until THEN 1 ELSE 0 END), 0) AS INTEGER) AS shipped
FROM threads w
LEFT JOIN projects p ON p.id = w.project_id
WHERE w.kind = 'work' AND w.hidden = 0 AND w.origin_bot_id IS NULL
  AND ((w.created_at >= @since AND w.created_at < @until)
       OR (w.state_changed_at >= @since AND w.state_changed_at < @until)
       OR (w.last_message_at >= @since AND w.last_message_at < @until)
       OR (w.shipped_at >= @since AND w.shipped_at < @until)
       OR (w.archived_at >= @since AND w.archived_at < @until))
GROUP BY project_name, w.state
ORDER BY project_name, w.state;

-- Pull requests linked to the given threads (no title or author: text outsiders control stays out of the prompt).
-- name: ListRecapPulls :many
SELECT tp.thread_id, p.repo_full_name, p.number, p.state, p.draft, p.checks, p.merged_at
FROM thread_pulls tp
JOIN github_pulls p ON p.repo_id = tp.repo_id AND p.number = tp.number
WHERE tp.unlinked = 0 AND tp.thread_id IN (sqlc.slice('thread_ids'))
ORDER BY tp.thread_id, p.repo_full_name, p.number;

-- The bot's work items that are open, or that had activity in the window.
-- name: ListRecapItems :many
SELECT i.id, i.number, i.title, i.status, i.wait_note, i.created_by, i.last_activity_at, i.closed_at
FROM work_items i
WHERE i.bot_id = @bot_id
  AND (i.status IN ('planned', 'working', 'waiting') OR (i.last_activity_at >= @since AND i.last_activity_at < @until))
ORDER BY i.last_activity_at DESC, i.number DESC
LIMIT @lim;

-- Events on the bot's work items in the window, oldest first.
-- name: ListRecapItemEvents :many
SELECT i.number, e.kind, e.actor_kind, e.data, e.created_at
FROM work_item_events e
JOIN work_items i ON i.id = e.item_id
WHERE i.bot_id = @bot_id AND e.created_at >= @since AND e.created_at < @until
ORDER BY e.id
LIMIT @lim;

-- Runs of the bot's schedules started in the window, oldest first.
-- name: ListRecapScheduleRuns :many
SELECT s.name, r.status, r.started_at, r.finished_at, r.thread_id, r.error
FROM schedule_runs r
JOIN schedules s ON s.id = r.schedule_id
WHERE COALESCE(s.bot_id, 'bot_primary') = CAST(@bot_id AS TEXT)
  AND r.started_at >= @since AND r.started_at < @until
  AND (s.hand_to_assistant = 1
       OR (s.created_by = 'agent' AND s.mode = 'new_thread' AND s.space_id IS NULL)
       OR (s.created_by = 'agent' AND s.bot_id IS NOT NULL)
       OR (s.mode = 'thread' AND EXISTS (
         SELECT 1 FROM threads m
         WHERE m.id = s.thread_id AND m.kind = 'assistant' AND m.main = 1
           AND COALESCE(m.bot_id, 'bot_primary') = COALESCE(s.bot_id, 'bot_primary'))))
ORDER BY r.started_at, r.id
LIMIT @lim;

-- Recaps of a bot waiting in the inbox for a restricted turn (main bot rows have bot_id NULL).
-- name: CountPendingRecapInbox :one
SELECT COUNT(*) FROM assistant_inbox
WHERE kind = 'recap' AND restricted = 1 AND delivered_at IS NULL AND COALESCE(bot_id, 'bot_primary') = CAST(@bot_id AS TEXT);

-- name: CountOpenBotSuggestions :one
SELECT COUNT(*) FROM bot_suggestions WHERE bot_id = @bot_id AND status = 'open';

-- Every unarchived bot with its recap settings (system jobs overview).
-- name: ListRecapBots :many
SELECT id, is_primary, archived_at, recap_enabled, recap_minute, recap_days, recap_tz, recap_next_at
FROM bots WHERE archived_at IS NULL ORDER BY is_primary DESC, created_at, id;
