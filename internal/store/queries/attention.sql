-- M48: read-only aggregation of what bots are waiting on the owner for and what comes next (coord/attention.go).
-- Ownership is always the conversation's COALESCE(bot_id, 'bot_primary'); archived bots and archived or hidden
-- conversations are left out. The Space coordinator (kind = 'space') is not a bot.

-- Pending confirmation and gate cards younger than @since, with the gate review behind a gate card.
-- name: ListAttentionConfirmations :many
SELECT c.id, c.thread_id, c.action, c.target, c.summary, c.params, c.created_at,
       CAST(COALESCE(t.bot_id, 'bot_primary') AS TEXT) AS bot_id,
       g.id AS review_id, g.reason AS review_reason, g.card AS review_card
FROM assistant_confirmations c
JOIN threads t ON t.id = c.thread_id
JOIN bots b ON b.id = COALESCE(t.bot_id, 'bot_primary')
LEFT JOIN gate_reviews g ON g.confirmation_id = c.id
WHERE c.state = 'pending' AND c.created_at > @since
  AND t.kind = 'assistant' AND t.archived_at IS NULL AND t.hidden = 0 AND b.archived_at IS NULL
  AND (CAST(@bot_id AS TEXT) = '' OR COALESCE(t.bot_id, 'bot_primary') = CAST(@bot_id AS TEXT))
ORDER BY c.created_at, c.id;

-- Gate reviews queued behind another card of the same bot (no card frame yet).
-- name: ListAttentionGateQueue :many
SELECT g.id, g.thread_id, g.target, g.reason, g.card, g.created_at, b.id AS bot_id
FROM bots b
JOIN gate_reviews g ON g.bot_id = b.id AND g.outcome = 'queued'
JOIN threads t ON t.id = g.thread_id
WHERE b.archived_at IS NULL AND t.kind = 'assistant' AND t.archived_at IS NULL AND t.hidden = 0
  AND (CAST(@bot_id AS TEXT) = '' OR b.id = CAST(@bot_id AS TEXT))
ORDER BY g.created_at, g.id;

-- A conversation that can carry the owner's attention items (kind assistant, not archived or hidden, bot not archived).
-- name: GetAttentionConversation :one
SELECT t.id, t.title, t.state, t.state_changed_at, CAST(COALESCE(t.bot_id, 'bot_primary') AS TEXT) AS bot_id
FROM threads t
JOIN bots b ON b.id = COALESCE(t.bot_id, 'bot_primary')
WHERE t.id = @id AND t.kind = 'assistant' AND t.archived_at IS NULL AND t.hidden = 0 AND b.archived_at IS NULL;

-- Conversations waiting for input: the fallback for asks whose request frames are not in memory (after a restart).
-- name: ListAttentionAwaitingConversations :many
SELECT t.id, t.title, t.state, t.state_changed_at, CAST(COALESCE(t.bot_id, 'bot_primary') AS TEXT) AS bot_id
FROM threads t
JOIN bots b ON b.id = COALESCE(t.bot_id, 'bot_primary')
WHERE t.kind = 'assistant' AND t.state = 'awaiting_input' AND t.archived_at IS NULL AND t.hidden = 0 AND b.archived_at IS NULL
  AND (CAST(@bot_id AS TEXT) = '' OR COALESCE(t.bot_id, 'bot_primary') = CAST(@bot_id AS TEXT))
ORDER BY t.state_changed_at, t.id;

-- Work threads a bot sent out that wait for the owner, failed, or are running.
-- name: ListAttentionWorkers :many
SELECT w.id, w.title, w.state, w.state_changed_at, b.id AS bot_id
FROM threads w
JOIN bots b ON b.id = w.origin_bot_id
WHERE w.kind = 'work' AND w.archived_at IS NULL AND w.hidden = 0 AND b.archived_at IS NULL
  AND w.state IN ('awaiting_input', 'error', 'working', 'provisioning')
  AND (CAST(@bot_id AS TEXT) = '' OR w.origin_bot_id = CAST(@bot_id AS TEXT))
ORDER BY w.state_changed_at, w.id;

-- Open input notifications of a thread (unresolved), oldest first.
-- name: ListAttentionNotifications :many
SELECT * FROM notifications
WHERE thread_id = @thread_id AND kind = 'input' AND resolved_at IS NULL
ORDER BY created_at, id;

-- A bot's upcoming schedules (bot = COALESCE(bot_id, primary)): enabled with a next run, and
--   - handed to the assistant;
--   - an agent's new_thread schedule outside Spaces: only the assistant's set_schedule makes those (orb schedule.* is
--     thread mode only, the Space coordinator always writes space_id), and the primary bot leaves bot_id NULL;
--   - an agent's schedule with a bot_id: a special bot's thread schedule on another thread;
--   - a reminder on that bot's main line.
-- Known gap: the primary bot's thread schedules on other threads look like orb schedule.* ones and are not listed.
-- name: ListAttentionSchedules :many
SELECT s.id, s.name, s.mode, s.thread_id, s.next_run_at, CAST(COALESCE(s.bot_id, 'bot_primary') AS TEXT) AS bot_id
FROM schedules s
JOIN bots b ON b.id = COALESCE(s.bot_id, 'bot_primary')
WHERE s.enabled = 1 AND s.next_run_at IS NOT NULL AND b.archived_at IS NULL
  AND (CAST(@bot_id AS TEXT) = '' OR COALESCE(s.bot_id, 'bot_primary') = CAST(@bot_id AS TEXT))
  AND (s.hand_to_assistant = 1
       OR (s.created_by = 'agent' AND s.mode = 'new_thread' AND s.space_id IS NULL)
       OR (s.created_by = 'agent' AND s.bot_id IS NOT NULL)
       OR (s.mode = 'thread' AND EXISTS (
         SELECT 1 FROM threads m
         WHERE m.id = s.thread_id AND m.kind = 'assistant' AND m.main = 1
           AND COALESCE(m.bot_id, 'bot_primary') = COALESCE(s.bot_id, 'bot_primary'))))
ORDER BY s.next_run_at, s.id;

-- GitHub triggers handed to the assistant across all projects, with the project's repository.
-- name: ListAttentionTriggers :many
SELECT g.id, g.name, g.event, g.label, g.last_run_at, g.run_count, g.project_id, p.repo_url,
       CAST(COALESCE(g.bot_id, 'bot_primary') AS TEXT) AS bot_id
FROM github_triggers g
JOIN projects p ON p.id = g.project_id
JOIN bots b ON b.id = COALESCE(g.bot_id, 'bot_primary')
WHERE g.enabled = 1 AND g.hand_to_assistant = 1 AND p.archived_at IS NULL AND b.archived_at IS NULL
  AND (CAST(@bot_id AS TEXT) = '' OR COALESCE(g.bot_id, 'bot_primary') = CAST(@bot_id AS TEXT))
ORDER BY g.created_at, g.id;

-- Active follow-up topics (they belong to the primary bot only), soonest first.
-- name: ListAttentionTopics :many
SELECT id, title, next_run_at FROM research_topics
WHERE state = 'active'
ORDER BY next_run_at IS NULL, next_run_at, id;

-- M49: open patrol suggestions younger than @since (older ones have expired; the patrol sweep marks them), oldest first.
-- name: ListAttentionSuggestions :many
SELECT g.id, g.bot_id, g.kind, g.title, g.why, g.ask, g.link, g.ref_thread_id, g.ref_project_id, g.created_at
FROM bot_suggestions g
JOIN bots b ON b.id = g.bot_id
WHERE g.status = 'open' AND g.created_at > @since AND b.archived_at IS NULL
  AND (CAST(@bot_id AS TEXT) = '' OR g.bot_id = CAST(@bot_id AS TEXT))
ORDER BY g.created_at, g.id;
