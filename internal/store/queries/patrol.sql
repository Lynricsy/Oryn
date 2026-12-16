-- M49: patrol (internal/patrol). Rule-based candidates from what a bot is responsible for, and the suggestion cards
-- made from them. Ownership follows M48 (coord/attention.go): work threads by origin_bot_id, schedules by
-- COALESCE(bot_id, 'bot_primary') with the same predicate as ListAttentionSchedules.

-- name: GetBotPatrol :one
SELECT b.id, b.is_primary, b.patrol, b.archived_at, s.last_run_at, b.suggest_daily
FROM bots b
LEFT JOIN bot_patrol_state s ON s.bot_id = b.id
WHERE b.id = @id;

-- name: ListPatrolBots :many
SELECT b.id, b.is_primary, b.patrol, b.archived_at, s.last_run_at, b.suggest_daily
FROM bots b
LEFT JOIN bot_patrol_state s ON s.bot_id = b.id
ORDER BY b.id;

-- NULL = back to the default.
-- name: SetBotPatrol :execrows
UPDATE bots SET patrol = sqlc.narg(patrol) WHERE id = @id;

-- NULL = back to the default.
-- name: SetBotSuggestDaily :execrows
UPDATE bots SET suggest_daily = sqlc.narg(suggest_daily) WHERE id = @id;

-- name: CountBotAuthoredSuggestions :one
SELECT COUNT(*) FROM bot_suggestions WHERE bot_id = @bot_id AND kind = 'bot' AND created_at > @since;

-- name: CountOpenBotAuthoredSuggestions :one
SELECT COUNT(*) FROM bot_suggestions WHERE bot_id = @bot_id AND kind = 'bot' AND status = 'open';

-- name: SetBotPatrolRun :exec
INSERT INTO bot_patrol_state (bot_id, last_run_at) VALUES (@bot_id, @last_run_at)
ON CONFLICT (bot_id) DO UPDATE SET last_run_at = excluded.last_run_at;

-- What a bot is responsible for: work threads it sent out (not archived or hidden), its schedules, and its open work items.
-- name: GetPatrolScope :one
SELECT
    (SELECT COUNT(*) FROM threads w
     WHERE w.kind = 'work' AND w.origin_bot_id = CAST(@bot_id AS TEXT) AND w.archived_at IS NULL AND w.hidden = 0) AS threads,
    (SELECT COUNT(*) FROM schedules s
     WHERE COALESCE(s.bot_id, 'bot_primary') = CAST(@bot_id AS TEXT)
       AND (s.hand_to_assistant = 1
            OR (s.created_by = 'agent' AND s.mode = 'new_thread' AND s.space_id IS NULL)
            OR (s.created_by = 'agent' AND s.bot_id IS NOT NULL)
            OR (s.mode = 'thread' AND EXISTS (
              SELECT 1 FROM threads m
              WHERE m.id = s.thread_id AND m.kind = 'assistant' AND m.main = 1
                AND COALESCE(m.bot_id, 'bot_primary') = COALESCE(s.bot_id, 'bot_primary'))))) AS schedules,
    (SELECT COUNT(*) FROM work_items i
     WHERE i.bot_id = CAST(@bot_id AS TEXT) AND i.status IN ('planned', 'working', 'waiting')) AS items;

-- The bot's work items in progress (working / waiting) with no activity since @before and no live linked thread.
-- name: ListPatrolStaleItems :many
SELECT i.id, i.number, i.title, i.status, i.last_activity_at
FROM work_items i
WHERE i.bot_id = CAST(@bot_id AS TEXT) AND i.status IN ('working', 'waiting') AND i.last_activity_at <= @before
  AND NOT EXISTS (
    SELECT 1 FROM work_item_links l
    JOIN threads w ON w.id = l.ref
    WHERE l.item_id = i.id AND l.kind = 'thread' AND w.state IN ('provisioning', 'working', 'awaiting_input'))
ORDER BY i.last_activity_at, i.number;

-- Open pull requests (with a CI verdict) linked to work threads the bot sent out. One row per (thread, PR).
-- name: ListPatrolPulls :many
SELECT p.repo_id, p.number, p.repo_full_name, p.title, p.draft, p.head_sha, p.author_login, p.html_url, p.checks,
       p.checks_sha, p.updated_at, w.id AS thread_id, w.project_id
FROM threads w
JOIN thread_pulls tp ON tp.thread_id = w.id AND tp.unlinked = 0
JOIN github_pulls p ON p.repo_id = tp.repo_id AND p.number = tp.number
WHERE w.kind = 'work' AND w.origin_bot_id = CAST(@bot_id AS TEXT) AND w.archived_at IS NULL AND w.hidden = 0
  AND p.state = 'open' AND p.checks IN ('failure', 'success')
ORDER BY p.updated_at, p.repo_id, p.number, w.id;

-- Work threads the bot sent out that failed or are working (the caller checks for silence).
-- name: ListPatrolThreads :many
SELECT w.id, w.title, w.state, w.state_changed_at, w.last_message_at, w.project_id
FROM threads w
WHERE w.kind = 'work' AND w.origin_bot_id = CAST(@bot_id AS TEXT) AND w.archived_at IS NULL AND w.hidden = 0
  AND w.state IN ('error', 'working')
ORDER BY w.state_changed_at, w.id;

-- The bot's schedules whose latest finished run (completed or failed) failed after @since.
-- name: ListPatrolFailedSchedules :many
SELECT s.id, s.name, s.project_id, r.id AS run_id, r.thread_id AS run_thread_id, r.error, r.started_at
FROM schedules s
JOIN schedule_runs r ON r.id = (
    SELECT x.id FROM schedule_runs x
    WHERE x.schedule_id = s.id AND x.status IN ('completed', 'failed')
    ORDER BY x.started_at DESC, x.id DESC LIMIT 1)
WHERE COALESCE(s.bot_id, 'bot_primary') = CAST(@bot_id AS TEXT)
  AND r.status = 'failed' AND r.started_at > @since
  AND (s.hand_to_assistant = 1
       OR (s.created_by = 'agent' AND s.mode = 'new_thread' AND s.space_id IS NULL)
       OR (s.created_by = 'agent' AND s.bot_id IS NOT NULL)
       OR (s.mode = 'thread' AND EXISTS (
         SELECT 1 FROM threads m
         WHERE m.id = s.thread_id AND m.kind = 'assistant' AND m.main = 1
           AND COALESCE(m.bot_id, 'bot_primary') = COALESCE(s.bot_id, 'bot_primary'))))
ORDER BY r.started_at, s.id;

-- name: InsertBotSuggestion :execrows
INSERT INTO bot_suggestions (id, bot_id, key, kind, title, why, ask, link, ref_thread_id, ref_project_id, status, created_at)
VALUES (@id, @bot_id, @key, @kind, @title, @why, @ask, sqlc.narg(link), sqlc.narg(ref_thread_id), sqlc.narg(ref_project_id),
        'open', @created_at)
ON CONFLICT (bot_id, key) WHERE status = 'open' DO NOTHING;

-- name: GetBotSuggestion :one
SELECT * FROM bot_suggestions WHERE id = @id;

-- name: ListOpenBotSuggestions :many
SELECT * FROM bot_suggestions WHERE bot_id = @bot_id AND status = 'open' ORDER BY created_at, id;

-- Recent suggestions of a bot, any status, newest first.
-- name: ListRecentBotSuggestions :many
SELECT * FROM bot_suggestions WHERE bot_id = @bot_id ORDER BY created_at DESC, id DESC LIMIT @lim;

-- Keys not to raise again: dismissed after @dismissed_since; accepted, or expired for age (open at least @open_ttl ms),
-- after @kept_since. Suggestions expired because their condition went away or patrol was turned off do not block.
-- name: ListBlockedSuggestionKeys :many
SELECT DISTINCT key FROM bot_suggestions
WHERE bot_id = @bot_id
  AND ((status = 'dismissed' AND resolved_at > @dismissed_since)
       OR (status = 'accepted' AND resolved_at > @kept_since)
       OR (status = 'expired' AND resolved_at > @kept_since AND resolved_at - created_at >= CAST(@open_ttl AS INTEGER)));

-- Only from open, only once; an open suggestion created before @created_after has already expired.
-- name: ResolveBotSuggestion :execrows
UPDATE bot_suggestions SET status = @status, resolved_at = @resolved_at
WHERE id = @id AND bot_id = @bot_id AND status = 'open' AND created_at > @created_after;

-- name: ExpireBotSuggestion :execrows
UPDATE bot_suggestions SET status = 'expired', resolved_at = @resolved_at WHERE id = @id AND status = 'open';

-- name: ExpireBotSuggestions :execrows
UPDATE bot_suggestions SET status = 'expired', resolved_at = @resolved_at WHERE bot_id = @bot_id AND status = 'open';

-- Rule-made suggestions only: the bot's own proposals and its recap's suggestions outlive a patrol switch-off.
-- name: ExpirePatrolSuggestions :execrows
UPDATE bot_suggestions SET status = 'expired', resolved_at = @resolved_at
WHERE bot_id = @bot_id AND status = 'open' AND kind NOT IN ('bot', 'recap');

-- name: ExpireOldBotSuggestions :execrows
UPDATE bot_suggestions SET status = 'expired', resolved_at = @resolved_at WHERE status = 'open' AND created_at <= @before;

-- name: DeleteOldBotSuggestions :execrows
DELETE FROM bot_suggestions
WHERE (status = 'dismissed' AND resolved_at < @dismissed_before)
   OR (status IN ('accepted', 'expired') AND resolved_at < @kept_before);
