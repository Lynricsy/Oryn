-- Threads and labels.

-- kind: work | space | assistant (M9); schedule_id / schedule_run: set when a new_thread schedule run created it.
-- cwd / worktree (M11b): a runner thread's working directory and the {repo, dir, branch} JSON of the worktree Oryn made.
-- research (M26): 'web' | 'private' for the hidden researcher conversations, NULL otherwise.
-- untrusted (M38): created from outside the owner's hands (access token, webhook, or a child of either).
-- bot_id (M44): the bot an assistant conversation belongs to; NULL for other kinds. An assistant conversation created
-- without one belongs to the primary bot (so threads_main still allows one main conversation per bot).
-- bot_only (0142): a bot's thread kept off the owner's thread sidebar (shown on the bot's page only).
-- muted (0154): the thread sends no notifications.
-- name: CreateThread :exec
INSERT INTO threads (id, project_id, orb_id, title, title_source, state, state_changed_at, parent_thread_id,
                     forked_from_entry_id, session_dir, model, thinking_level, color, created_at, updated_at, short_code,
                     kind, space_id, schedule_id, schedule_run, cwd, worktree, main, hidden, research,
                     agent_role, append_system_prompt, allowed_tools, untrusted, bot_id, origin_bot_id, bot_only, muted, image_scope)
VALUES (@id, @project_id, @orb_id, @title, @title_source, @state, @state_changed_at, @parent_thread_id,
        @forked_from_entry_id, @session_dir, @model, @thinking_level, @color, @created_at, @updated_at, @short_code,
        @kind, @space_id, @schedule_id, @schedule_run, sqlc.narg(cwd), sqlc.narg(worktree),
        COALESCE(CAST(sqlc.narg(main) AS INTEGER), 0), COALESCE(CAST(sqlc.narg(hidden) AS INTEGER), 0),
        sqlc.narg(research), sqlc.narg(agent_role), sqlc.narg(append_system_prompt), sqlc.narg(allowed_tools), @untrusted,
        COALESCE(CAST(sqlc.narg(bot_id) AS TEXT),
                 CASE WHEN @kind = 'assistant' THEN (SELECT b.id FROM bots b WHERE b.is_primary = 1) END),
        sqlc.narg(origin_bot_id), COALESCE(CAST(sqlc.narg(bot_only) AS INTEGER), 0),
        COALESCE(CAST(sqlc.narg(muted) AS INTEGER), 0), sqlc.narg('image_scope'));

-- Oldest spare assistant conversation on the coordinator orb (hidden = 1, see 0052). Researchers are never spares.
-- name: GetSpareThread :one
SELECT * FROM threads WHERE orb_id = @orb_id AND hidden = 1 AND kind = 'assistant' AND archived_at IS NULL
  AND research IS NULL
ORDER BY created_at LIMIT 1;

-- Claim a spare: make it visible and stamp created_at with the claim time (lists sort by it). Only while still hidden.
-- name: ClaimSpareThread :execrows
UPDATE threads SET hidden = 0, created_at = @now, updated_at = @now, state_changed_at = @now
WHERE id = @id AND hidden = 1 AND research IS NULL;

-- The researcher conversation of a role (M26); no archived filter: the unique index has none either.
-- name: GetResearchThread :one
SELECT * FROM threads WHERE research = @role;

-- name: GetThread :one
SELECT * FROM threads WHERE id = @id;

-- Thread short code (last 12 hex of the id) in portal host names -> thread (M4).
-- name: GetThreadByShortCode :one
SELECT * FROM threads WHERE short_code = CAST(@short_code AS TEXT);

-- GET threads?state=&project=&archived=&q=&kind=&space= ; a NULL filter means unrestricted
-- (the service passes kind = 'work' unless the caller asks for "all").
-- name: ListThreads :many
SELECT * FROM threads
WHERE (CAST(sqlc.narg(state) AS TEXT) IS NULL OR state = CAST(sqlc.narg(state) AS TEXT))
  AND (CAST(sqlc.narg(project_id) AS TEXT) IS NULL OR project_id = CAST(sqlc.narg(project_id) AS TEXT))
  AND (CAST(sqlc.narg(kind) AS TEXT) IS NULL OR kind = CAST(sqlc.narg(kind) AS TEXT))
  AND (CAST(sqlc.narg(space_id) AS TEXT) IS NULL OR space_id = CAST(sqlc.narg(space_id) AS TEXT))
  AND (CAST(sqlc.narg(archived) AS BOOLEAN) IS NULL OR (archived_at IS NOT NULL) = CAST(sqlc.narg(archived) AS BOOLEAN))
  AND (CAST(sqlc.narg(q) AS TEXT) IS NULL OR title LIKE '%' || CAST(sqlc.narg(q) AS TEXT) || '%')
ORDER BY pinned DESC, COALESCE(last_message_at, updated_at) DESC, id;

-- List payloads never include startup frames, fork operations, prompts or tool policies.
-- Counts must include children excluded by the outer filters (including hidden and archived children).
-- Forks (forked_from_entry_id set) are standalone threads in the sidebar, so only dispatched children count.
-- name: ListThreadSummaries :many
SELECT t.id, t.project_id, t.orb_id, t.title, t.title_source, t.state, t.state_changed_at,
       t.parent_thread_id, t.forked_from_entry_id, t.leaf_entry_id, t.model, t.thinking_level,
       t.color, t.pinned, t.snoozed_until, t.archived_at, t.unread, t.created_at, t.updated_at,
       t.last_message_at, t.last_prompt_at, t.kind, t.space_id, t.shipped_at, t.schedule_id,
       t.schedule_run, t.cwd, t.worktree, t.main, t.bot_id, t.origin_bot_id, t.bot_only, t.muted, t.hidden, t.workspace_archive_id,
       t.agent_role, t.model_role, t.model_role_alias,
       CAST(COALESCE(c.total, 0) AS INTEGER) AS child_count,
       CAST(COALESCE(c.done, 0) AS INTEGER) AS child_done
FROM threads t LEFT JOIN (
    SELECT parent_thread_id, COUNT(*) AS total, SUM(state = 'idle') AS done
    FROM threads WHERE parent_thread_id IS NOT NULL AND forked_from_entry_id IS NULL GROUP BY parent_thread_id
) c ON c.parent_thread_id = t.id
WHERE t.hidden = 0
  AND (CAST(@state AS TEXT) = '' OR t.state = @state)
  AND (CAST(@kind AS TEXT) = 'all' OR t.kind = @kind)
  AND (CAST(@space AS TEXT) = '' OR t.space_id = @space)
  AND (CAST(@origin AS TEXT) = '' OR t.origin_bot_id = @origin)
  AND (CAST(@project AS TEXT) = '' OR CASE WHEN @project = 'none' THEN t.project_id IS NULL ELSE t.project_id = @project END)
  AND (CAST(sqlc.narg(archived) AS BOOLEAN) IS NULL OR (t.archived_at IS NOT NULL) = CAST(sqlc.narg(archived) AS BOOLEAN))
ORDER BY t.archived_at IS NOT NULL, t.pinned DESC, COALESCE(t.last_message_at, t.updated_at) DESC, t.id;

-- name: GetThreadIndex :one
SELECT t.id, t.project_id, t.orb_id, t.title, t.title_source, t.state, t.state_changed_at,
       t.parent_thread_id, t.forked_from_entry_id, t.leaf_entry_id, t.model, t.thinking_level,
       t.color, t.pinned, t.snoozed_until, t.archived_at, t.unread, t.created_at, t.updated_at,
       t.last_message_at, t.last_prompt_at, t.kind, t.space_id, t.shipped_at, t.schedule_id,
       t.schedule_run, t.cwd, t.worktree, t.main, t.bot_id, t.origin_bot_id, t.bot_only, t.muted, t.hidden, t.workspace_archive_id,
       t.agent_role, t.model_role, t.model_role_alias,
       CAST(c.total AS INTEGER) AS child_count,
       CAST(COALESCE(c.done, 0) AS INTEGER) AS child_done
FROM threads t CROSS JOIN (
    SELECT COUNT(*) AS total, SUM(state = 'idle') AS done
    FROM threads WHERE parent_thread_id = CAST(@id AS TEXT) AND forked_from_entry_id IS NULL
) c
WHERE t.id = @id;

-- M52 GET intake/targets: the 8 most recent unarchived, visible work threads, by the owner's last prompt (threads the
-- owner never prompted fall back to updated_at).
-- name: ListIntakeThreads :many
SELECT * FROM threads
WHERE kind = 'work' AND archived_at IS NULL AND hidden = 0
ORDER BY COALESCE(last_prompt_at, updated_at) DESC, id
LIMIT 8;

-- name: ListThreadsByOrb :many
SELECT * FROM threads WHERE orb_id = @orb_id ORDER BY created_at;

-- Startup reconciliation (threads.unbindDeletedOrbs): deleted orbs that threads still point at. The deleted transition
-- committed but the control plane stopped before its event was handled, so nothing cleared those threads' orb_id.
-- Orbs are only soft-deleted, and threads.orb_id is ON DELETE SET NULL, so a missing orb row cannot leave such a thread.
-- name: ListDeletedOrbsWithThreads :many
SELECT DISTINCT o.id FROM threads t JOIN orbs o ON o.id = t.orb_id WHERE o.state = 'deleted' ORDER BY o.id;

-- name: ListThreadsByOrbSince :many
SELECT id, title, created_at, cwd, kind FROM threads WHERE orb_id = @orb_id AND created_at >= @since AND hidden = 0 ORDER BY created_at;

-- name: CountWorkingThreadsByOrb :one
SELECT COUNT(*) FROM threads WHERE orb_id = @orb_id AND state = 'working';

-- Work threads an orb thread may pull from (`oryn thread list`), with the pull rule applied before LIMIT so excluded
-- threads cannot push allowed ones out: unarchived, visible, with an orb, other than @id, not on a runner (no cwd, orb
-- kind not 'runner' = orbs.KindRunner); @id's children or its parent ('' = none), or, when @siblings (the caller is not
-- on an automation orb), threads in @project_id / @space_id ('' = none) whose orb is not an automation orb. Most recent
-- activity first. Threads of the projects in @mounted_project_ids (a JSON array: the projects linked-mounted on the caller's
-- orb, or those a new thread would mount) count as siblings too (one-way: mounting B lets A's thread see B's threads, not the
-- reverse). The service re-checks each row with the same rule.
-- name: ListThreadPullCandidates :many
SELECT * FROM threads
WHERE kind = 'work' AND archived_at IS NULL AND hidden = 0 AND orb_id IS NOT NULL AND id <> CAST(@id AS TEXT)
  AND cwd IS NULL AND orb_id NOT IN (SELECT o.id FROM orbs o WHERE o.kind = 'runner')
  AND (parent_thread_id = CAST(@id AS TEXT) OR id = CAST(@parent_id AS TEXT)
       OR (CAST(@siblings AS BOOLEAN)
           AND orb_id NOT IN (SELECT o.id FROM orbs o WHERE o.automation)
           AND (project_id = CAST(@project_id AS TEXT) OR space_id = CAST(@space_id AS TEXT)
                OR project_id IN (SELECT value FROM json_each(CAST(@mounted_project_ids AS TEXT))))))
ORDER BY COALESCE(last_message_at, updated_at) DESC, id
LIMIT CAST(@lim AS INTEGER);

-- Full write-back for PATCH threads/{id} (handler reads, merges, writes).
-- name: UpdateThreadMeta :execrows
UPDATE threads SET title = @title, title_source = @title_source, color = @color, pinned = @pinned,
    snoozed_until = @snoozed_until, archived_at = @archived_at, unread = @unread, muted = @muted, updated_at = @updated_at
WHERE id = @id;

-- name: SetThreadState :exec
UPDATE threads SET state = @state, state_changed_at = @state_changed_at, updated_at = @state_changed_at WHERE id = @id;

-- name: SetThreadOrb :exec
UPDATE threads SET orb_id = @orb_id, updated_at = @updated_at WHERE id = @id;

-- name: SetThreadLeaf :exec
UPDATE threads SET leaf_entry_id = @leaf_entry_id WHERE id = @id;

-- Threads whose model role still has to be filled in after the upgrade, newest first.
-- name: ListModelRoleBackfillThreads :many
SELECT id, leaf_entry_id, archived_at FROM threads WHERE id < @before_id ORDER BY id DESC LIMIT @limit;

-- The model role in effect at the end of the active branch; 0 rows when nothing changed.
-- name: SetThreadModelRole :execrows
UPDATE threads SET model_role = @model_role, model_role_alias = @model_role_alias
WHERE id = @id AND (model_role IS NOT @model_role OR model_role_alias IS NOT @model_role_alias);

-- name: SetThreadUnread :exec
UPDATE threads SET unread = @unread WHERE id = @id;

-- name: SetThreadModel :exec
UPDATE threads SET model = @model, thinking_level = @thinking_level, updated_at = @updated_at WHERE id = @id;

-- name: SetThreadAutoTitle :execrows
UPDATE threads SET title = @title, updated_at = @updated_at WHERE id = @id AND title_source = 'auto';

-- name: SetThreadStandInTitle :execrows
UPDATE threads SET title = @title, updated_at = @updated_at WHERE id = @id AND title_source = 'auto' AND title = '';

-- last_prompt_at advances only when the batch has a user message (NULL keeps the old value).
-- name: TouchThreadLastMessage :exec
UPDATE threads SET last_message_at = @last_message_at, updated_at = @last_message_at,
    last_prompt_at = COALESCE(sqlc.narg(last_prompt_at), last_prompt_at)
WHERE id = @id;

-- name: DeleteThread :execrows
DELETE FROM threads WHERE id = @id;

-- name: AddThreadLabel :exec
INSERT OR IGNORE INTO thread_labels (thread_id, label) VALUES (@thread_id, @label);

-- name: RemoveThreadLabel :exec
DELETE FROM thread_labels WHERE thread_id = @thread_id AND label = @label;

-- name: ClearThreadLabels :exec
DELETE FROM thread_labels WHERE thread_id = @thread_id;

-- name: ListThreadLabels :many
SELECT label FROM thread_labels WHERE thread_id = @thread_id ORDER BY label;

-- name: ListLabelsForThreads :many
SELECT * FROM thread_labels WHERE thread_id IN (SELECT value FROM json_each(CAST(@ids AS TEXT))) ORDER BY thread_id, label;

-- M9: spaces, coordinator limits, new_thread schedule retention.

-- Moves a thread into a space (space_id) or out of it (NULL). The service only does this for kind = 'work'.
-- name: SetThreadSpace :execrows
UPDATE threads SET space_id = sqlc.narg(space_id), updated_at = @updated_at WHERE id = @id;

-- shipped_at NULL clears the mark.
-- name: SetThreadShipped :exec
UPDATE threads SET shipped_at = sqlc.narg(shipped_at), updated_at = @updated_at WHERE id = @id;

-- Tool groups an assistant conversation has loaded on demand (JSON array; NULL = none). Not a user-visible change: updated_at stays.
-- name: SetThreadToolGroups :exec
UPDATE threads SET tool_groups = sqlc.narg(tool_groups) WHERE id = @id;

-- Detaches the work threads of a deleted space (the space chat itself is deleted separately).
-- name: ClearSpaceThreads :exec
UPDATE threads SET space_id = NULL WHERE space_id = CAST(@space_id AS TEXT) AND kind = 'work';

-- Unarchived direct children created by an agent or coordinator (forks excluded).
-- name: CountOpenChildren :one
SELECT COUNT(*) FROM threads
WHERE parent_thread_id = CAST(@parent_thread_id AS TEXT) AND archived_at IS NULL AND forked_from_entry_id IS NULL;

-- Batch fetch thread titles by ID list (F13-07 / AP1-14: avoids full ListThreads scans).
-- name: ListThreadTitlesByIDs :many
SELECT id, title FROM threads WHERE id IN (sqlc.slice('ids'));

-- Batch fetch earliest thread title per orb ID for stats/orbs without full ListThreads scan.
-- name: ListOrbThreadTitlesByOrbs :many
SELECT orb_id, title FROM threads
WHERE orb_id IN (sqlc.slice('orb_ids'))
ORDER BY created_at, id;

-- Chunked entry deletion before deleting a long thread so write lock is not held for seconds (F13-03).
-- name: DeleteThreadEntriesBatch :execrows
DELETE FROM entries WHERE rowid IN (
    SELECT e.rowid FROM entries AS e WHERE e.thread_id = @thread_id ORDER BY e.seq LIMIT @lim
);

-- Threads created by agents / coordinators (have a parent, not a fork) since a point in time.
-- name: CountAgentThreadsSince :one
SELECT COUNT(*) FROM threads
WHERE parent_thread_id IS NOT NULL AND forked_from_entry_id IS NULL AND created_at >= @since;

-- Threads a conversation started (not forks) since a point in time, oldest first (M40 recovery: did create_thread take effect?).
-- name: ListChildThreadsSince :many
SELECT id, title, created_at FROM threads
WHERE parent_thread_id = CAST(@parent_thread_id AS TEXT) AND forked_from_entry_id IS NULL AND created_at >= @since
ORDER BY created_at, id;

-- Assistant conversations in a turn (M40 watchdog).
-- name: ListWorkingAssistantThreads :many
SELECT id, state_changed_at FROM threads
WHERE kind = 'assistant' AND state = 'working' AND archived_at IS NULL
ORDER BY id;

-- Space progress chart input.
-- name: ListSpaceThreadTimes :many
SELECT created_at, archived_at, shipped_at FROM threads
WHERE space_id = CAST(@space_id AS TEXT) AND kind = 'work'
ORDER BY created_at;

-- Unarchived threads created by a new_thread schedule, newest first (retention policy input).
-- name: ListScheduleThreads :many
SELECT id, state, pinned, orb_id FROM threads
WHERE schedule_id = CAST(@schedule_id AS TEXT) AND archived_at IS NULL
ORDER BY created_at DESC, id DESC;

-- Threads bound to an orb, archived included, except @except_id while it is still archived ('' = all of them):
-- an orb is reclaimed only when nothing else uses it. Re-checking archived_at here closes the race where the
-- keepLast run thread is unarchived between its Archive and this count.
-- name: CountOtherThreadsByOrb :one
SELECT COUNT(*) FROM threads
WHERE orb_id = CAST(@orb_id AS TEXT)
  AND (id <> CAST(@except_id AS TEXT) OR archived_at IS NULL);

-- Threads bound to an orb: all of them, and the unarchived ones (orb lifecycle follows its threads).
-- name: OrbThreadCounts :one
SELECT COUNT(*) AS total,
       CAST(COALESCE(SUM(CASE WHEN archived_at IS NULL THEN 1 ELSE 0 END), 0) AS INTEGER) AS unarchived
FROM threads WHERE orb_id = CAST(@orb_id AS TEXT);

-- Newest thread creation time of a project (warm-pool activity window, M11a); 0 = none.
-- name: MaxThreadCreatedAtByProject :one
SELECT CAST(COALESCE(MAX(created_at), 0) AS INTEGER) FROM threads
WHERE project_id = CAST(@project_id AS TEXT) AND kind = 'work';

-- The thread whose chat images this one shares: the first one in a chain of forks, itself when it is not a fork.
-- name: GetImageScope :one
SELECT CAST(COALESCE(image_scope, id) AS TEXT) AS image_scope FROM threads WHERE id = @id;
