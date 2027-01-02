-- Schedules (M9): one table, two delivery modes.
--   thread:     append the prompt to thread_id when due (at most one per thread).
--   new_thread: start a new thread in project_id (NULL = no project) on every run.

-- last_run_at, run_count and failures start at their defaults.
-- bot_id (M44): the bot the schedule belongs to (hand-off target, paused with it on archive); NULL = the primary bot.
-- name: InsertSchedule :exec
INSERT INTO schedules (id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt,
                       enabled, paused_reason, next_run_at, created_by, created_at, updated_at, model, thinking_level,
                       provider, orb_type, overlap, keep_last, hand_to_assistant, role, gate_host, gate_command, gate_timeout,
                       bot_id, self_initiated, show_in_thread_list, coordinator_space_id)
VALUES (@id, @mode, @thread_id, @project_id, @space_id, @name, @kind, @spec, @timezone, @run_at, @ends_at, @prompt,
        @enabled, @paused_reason, @next_run_at, @created_by, @created_at, @updated_at, @model, @thinking_level,
        @provider, @orb_type, @overlap, @keep_last, @hand_to_assistant, @role, @gate_host, @gate_command, @gate_timeout,
        sqlc.narg(bot_id), @self_initiated, @show_in_thread_list, sqlc.narg(coordinator_space_id));

-- Replaces the definition; the target (mode, thread_id, project_id), id, run_count and last_run_at stay.
-- Clears failures; paused_reason is whatever the caller passes (NULL, or 'user' when saved disabled).
-- Bumps rev (definition version).
-- name: UpdateScheduleDef :execrows
UPDATE schedules SET name = @name, kind = @kind, spec = @spec, timezone = @timezone, run_at = @run_at,
    ends_at = @ends_at, prompt = @prompt, enabled = @enabled, paused_reason = @paused_reason,
    next_run_at = @next_run_at, failures = 0, space_id = @space_id, role = @role, model = @model,
    thinking_level = @thinking_level, provider = @provider, orb_type = @orb_type, overlap = @overlap,
    keep_last = @keep_last, hand_to_assistant = @hand_to_assistant, gate_host = @gate_host, gate_command = @gate_command,
    gate_timeout = @gate_timeout, created_by = @created_by, bot_id = sqlc.narg(bot_id), updated_at = @updated_at,
    self_initiated = @self_initiated, show_in_thread_list = @show_in_thread_list,
    coordinator_space_id = sqlc.narg(coordinator_space_id), rev = rev + 1
WHERE id = @id;

-- M44: a bot was archived. Pauses its enabled schedules (bot_id) and the reminders on its main conversation
-- (@main_thread_id; '' = none) with paused_reason = bot_archived. Schedules already paused keep their reason.
-- Returns the paused ids. Bumps rev.
-- name: PauseSchedulesForBot :many
UPDATE schedules SET enabled = 0, paused_reason = 'bot_archived', next_run_at = NULL, updated_at = @now, rev = rev + 1
WHERE enabled = 1 AND (bot_id = CAST(@bot_id AS TEXT) OR thread_id = CAST(@main_thread_id AS TEXT))
RETURNING id;

-- M44: the schedules a bot's archive paused (only paused_reason = bot_archived; the owner's own pauses stay), for
-- unarchiving. The caller recomputes next_run_at per row (like ProjectUnarchived) and resumes each with
-- ResumeBotArchivedSchedule.
-- name: ListSchedulesPausedForBot :many
SELECT * FROM schedules
WHERE enabled = 0 AND paused_reason = 'bot_archived'
  AND (bot_id = CAST(@bot_id AS TEXT) OR thread_id = CAST(@main_thread_id AS TEXT))
ORDER BY created_at, id;

-- Compare-and-set from bot_archived: 0 rows = someone changed it meanwhile. Keeps failures (as ProjectUnarchived does).
-- name: ResumeBotArchivedSchedule :execrows
UPDATE schedules SET enabled = 1, paused_reason = NULL, next_run_at = sqlc.narg(next_run_at), updated_at = @updated_at,
    rev = rev + 1
WHERE id = @id AND enabled = 0 AND paused_reason = 'bot_archived';

-- Pauses the enabled thread-mode schedules a Space coordinator defined on threads that are no longer within that Space's
-- scope (the space's own chat, its threads, and the threads of its project; same rule as coord.spaceCovers).
-- Idempotent; returns the paused ids. Bumps rev.
-- name: PauseSchedulesOutOfScope :many
UPDATE schedules SET enabled = 0, paused_reason = 'out_of_scope', next_run_at = NULL, updated_at = @now, rev = rev + 1
WHERE enabled = 1 AND coordinator_space_id IS NOT NULL AND thread_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM threads t, spaces sp
                  WHERE t.id = schedules.thread_id AND sp.id = schedules.coordinator_space_id
                    AND (t.id = sp.thread_id OR t.space_id = sp.id OR t.project_id = sp.project_id))
RETURNING id;

-- The owner resumed a schedule whose thread is outside the coordinator's scope: it is the owner's from now on, so
-- PauseSchedulesOutOfScope leaves it alone. No-op while the thread is within scope.
-- name: ReleaseOutOfScopeSchedule :exec
UPDATE schedules SET coordinator_space_id = NULL
WHERE schedules.id = @id AND coordinator_space_id IS NOT NULL AND thread_id IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM threads t, spaces sp
                  WHERE t.id = schedules.thread_id AND sp.id = schedules.coordinator_space_id
                    AND (t.id = sp.thread_id OR t.space_id = sp.id OR t.project_id = sp.project_id));

-- name: GetSchedule :one
SELECT * FROM schedules WHERE id = @id;

-- The thread-mode schedule of a thread.
-- name: GetScheduleByThread :one
SELECT * FROM schedules WHERE thread_id = CAST(@thread_id AS TEXT);

-- Name uniqueness among new_thread schedules of one project (or among those without a project).
-- name: GetScheduleByProjectName :one
SELECT * FROM schedules
WHERE mode = 'new_thread' AND name = @name
  AND ((project_id IS NULL AND CAST(sqlc.narg(project_id) AS TEXT) IS NULL)
       OR project_id = CAST(sqlc.narg(project_id) AS TEXT))
LIMIT 1;

-- name: DeleteSchedule :execrows
DELETE FROM schedules WHERE id = @id;

-- name: DeleteScheduleByThread :execrows
DELETE FROM schedules WHERE thread_id = CAST(@thread_id AS TEXT);

-- A NULL filter means unrestricted.
--   space_id: new_thread schedules of the space plus thread-mode schedules on that space's threads.
--   no_project = true: new_thread schedules without a project.
-- name: ListSchedules :many
SELECT * FROM schedules
WHERE (CAST(sqlc.narg(mode) AS TEXT) IS NULL OR mode = CAST(sqlc.narg(mode) AS TEXT))
  AND (CAST(sqlc.narg(project_id) AS TEXT) IS NULL OR project_id = CAST(sqlc.narg(project_id) AS TEXT))
  AND (CAST(sqlc.narg(space_id) AS TEXT) IS NULL
       OR space_id = CAST(sqlc.narg(space_id) AS TEXT)
       OR thread_id IN (SELECT t.id FROM threads t WHERE t.space_id = CAST(sqlc.narg(space_id) AS TEXT)))
  AND (CAST(sqlc.narg(thread_id) AS TEXT) IS NULL OR thread_id = CAST(sqlc.narg(thread_id) AS TEXT))
  AND (NOT CAST(@no_project AS BOOLEAN) OR (mode = 'new_thread' AND project_id IS NULL))
ORDER BY created_at, id;

-- Enabled schedules of both modes (global cap).
-- name: CountEnabledSchedules :one
SELECT COUNT(*) FROM schedules WHERE enabled = 1;

-- Enabled schedules defined by one creator ('user' | 'agent'); per-creator cap.
-- name: CountEnabledSchedulesBy :one
SELECT COUNT(*) FROM schedules WHERE enabled = 1 AND created_by = @created_by;

-- Due schedules after the keyset cursor (after_at, after_id), oldest first: the tick walks every due row page by page,
-- so rows it skips (quarantined after repeated failures) cannot hide the rest behind a fixed first page.
-- name: ListDueSchedules :many
SELECT * FROM schedules
WHERE enabled = 1 AND next_run_at IS NOT NULL AND next_run_at <= CAST(@now AS INTEGER)
  AND (next_run_at > CAST(@after_at AS INTEGER) OR (next_run_at = CAST(@after_at AS INTEGER) AND id > CAST(@after_id AS TEXT)))
ORDER BY next_run_at, id
LIMIT @lim;

-- Earliest next_run_at among enabled schedules; 0 = nothing scheduled.
-- name: MinNextRun :one
SELECT CAST(COALESCE(MIN(next_run_at), 0) AS INTEGER) FROM schedules WHERE enabled = 1 AND next_run_at IS NOT NULL;

-- Earliest next_run_at strictly after @after; 0 = none (arming while overdue rows are quarantined).
-- name: MinNextRunAfter :one
SELECT CAST(COALESCE(MIN(next_run_at), 0) AS INTEGER) FROM schedules
WHERE enabled = 1 AND next_run_at IS NOT NULL AND next_run_at > CAST(@after AS INTEGER);

-- Written when a run fires (or RunNow): next_run_at NULL = will not fire again.
-- rev is bumped only when enabled changes (auto-finish / auto-pause), not on a plain fire.
-- name: AdvanceSchedule :exec
UPDATE schedules SET next_run_at = @next_run_at, last_run_at = @last_run_at, run_count = @run_count,
    rev = rev + (CASE WHEN enabled = @enabled THEN 0 ELSE 1 END),
    enabled = @enabled, paused_reason = @paused_reason, updated_at = @updated_at
WHERE id = @id;

-- Pause / resume / auto-pause. Resuming recomputes next_run_at and normally resets failures. Bumps rev.
-- name: SetScheduleEnabled :exec
UPDATE schedules SET enabled = @enabled, paused_reason = @paused_reason, next_run_at = @next_run_at,
    failures = @failures, updated_at = @updated_at, rev = rev + 1
WHERE id = @id;

-- name: SetScheduleFailures :exec
UPDATE schedules SET failures = @failures WHERE id = @id;

-- Thread.schedule for one thread (thread-mode schedule only).
-- name: GetScheduleSummary :one
SELECT s.id,s.enabled,s.next_run_at,c.resume_at AS quota_resume_at,c.reason AS quota_reason,
  EXISTS (SELECT 1 FROM schedule_runs r WHERE r.id=(SELECT x.id FROM schedule_runs x
    WHERE x.schedule_id=s.id AND x.trigger<>'manual' ORDER BY x.started_at DESC,x.id DESC LIMIT 1)
    AND r.status='skipped' AND r.error='quota_waiting' AND s.enabled AND s.kind='once' AND s.next_run_at>s.run_at) AS quota_pending
FROM schedules s LEFT JOIN thread_recoveries c ON c.thread_id=s.thread_id AND c.due_at IS NOT NULL
WHERE s.thread_id=CAST(@thread_id AS TEXT);

-- Thread.schedule for list paths: every thread-mode schedule.
-- name: ListScheduleSummaries :many
SELECT s.id,CAST(s.thread_id AS TEXT) AS thread_id,s.enabled,s.next_run_at,c.resume_at AS quota_resume_at,c.reason AS quota_reason,
  EXISTS (SELECT 1 FROM schedule_runs r WHERE r.id=(SELECT x.id FROM schedule_runs x
    WHERE x.schedule_id=s.id AND x.trigger<>'manual' ORDER BY x.started_at DESC,x.id DESC LIMIT 1)
    AND r.status='skipped' AND r.error='quota_waiting' AND s.enabled AND s.kind='once' AND s.next_run_at>s.run_at) AS quota_pending
FROM schedules s LEFT JOIN thread_recoveries c ON c.thread_id=s.thread_id AND c.due_at IS NOT NULL
WHERE s.mode='thread';

-- Runs.

-- payload is set only for trigger = webhook (the received request as JSON).
-- name: InsertScheduleRun :exec
INSERT INTO schedule_runs (id, schedule_id, thread_id, trigger, scheduled_for, missed, started_at, delivered_at,
                           finished_at, status, error, payload)
VALUES (@id, @schedule_id, @thread_id, @trigger, @scheduled_for, @missed, @started_at, @delivered_at,
        @finished_at, @status, @error, @payload);

-- name: GetScheduleRun :one
SELECT * FROM schedule_runs WHERE id = @id;

-- new_thread mode: the thread a run created.
-- name: SetScheduleRunThread :exec
UPDATE schedule_runs SET thread_id = @thread_id WHERE id = @id;

-- Unfinished runs of one schedule: pending + running, plus needs_input when include_needs_input.
-- name: CountOpenScheduleRuns :one
SELECT COUNT(*) FROM schedule_runs
WHERE schedule_id = @schedule_id
  AND (status IN ('pending', 'running') OR (CAST(@include_needs_input AS BOOLEAN) AND status = 'needs_input'));

-- All unfinished runs (scheduler recovery), oldest first.
-- name: ListOpenScheduleRuns :many
SELECT * FROM schedule_runs WHERE status IN ('pending', 'running', 'needs_input') ORDER BY started_at, id;

-- Delivered, unfinished runs (running / needs_input) in one thread with their schedule, newest first
-- (M42 gate: which schedule started the current turn, and whether the owner made it).
-- name: ListOpenScheduleRunsInThread :many
SELECT s.id AS schedule_id, s.name, s.prompt, s.created_by
FROM schedule_runs r JOIN schedules s ON s.id = r.schedule_id
WHERE r.thread_id = @thread_id AND r.status IN ('running', 'needs_input')
ORDER BY r.started_at DESC, r.id DESC;

-- NULL delivered_at / finished_at / error keep the stored value.
-- name: SetScheduleRunStatus :exec
UPDATE schedule_runs SET status = @status,
    delivered_at = COALESCE(sqlc.narg(delivered_at), delivered_at),
    finished_at = COALESCE(sqlc.narg(finished_at), finished_at),
    error = COALESCE(sqlc.narg(error), error)
WHERE id = @id;

-- Newest first.
-- name: ListScheduleRuns :many
SELECT * FROM schedule_runs WHERE schedule_id = @schedule_id ORDER BY started_at DESC, id DESC LIMIT @limit;

-- Keeps the newest @keep finished runs of a schedule; unfinished runs are never trimmed.
-- name: TrimScheduleRuns :exec
DELETE FROM schedule_runs
WHERE schedule_runs.schedule_id = CAST(@schedule_id AS TEXT)
  AND schedule_runs.status NOT IN ('pending', 'running', 'needs_input')
  AND schedule_runs.id NOT IN (SELECT r.id FROM schedule_runs r WHERE r.schedule_id = CAST(@schedule_id AS TEXT)
                               ORDER BY r.started_at DESC, r.id DESC LIMIT @keep);

-- Thread reports: one row per dispatch a coordinator conversation wants to hear back about. gen tags it (rep_<ULID>);
-- phase says how far it got (see migration 0186 and internal/coord/reportphase.go).

-- Replaces only the registration this conversation is still waiting on; one already being delivered stays.
-- name: UpsertThreadReport :exec
INSERT INTO thread_reports (thread_id, report_to, requested_at, gen) VALUES (@thread_id, @report_to, @requested_at, @gen)
ON CONFLICT (thread_id, report_to) WHERE phase = '' DO UPDATE SET requested_at = excluded.requested_at, gen = excluded.gen;

-- name: GetWaitingThreadReport :one
SELECT * FROM thread_reports WHERE thread_id = @thread_id AND report_to = @report_to AND phase = '';

-- Registrations that still owe the conversation something: not the ones it was already told are unconfirmed.
-- name: CountOpenThreadReports :one
SELECT COUNT(*) FROM thread_reports WHERE thread_id = @thread_id AND report_to = @report_to AND phase NOT IN ('noted', 'late');

-- name: GetThreadReportGen :one
SELECT * FROM thread_reports WHERE thread_id = @thread_id AND gen = @gen;

-- name: ListThreadReports :many
SELECT * FROM thread_reports WHERE thread_id = @thread_id ORDER BY requested_at, report_to;

-- Reply grants: when a report registration to a coordinator conversation ends (consumed or replaced), the thread may
-- still message that conversation back for a while after released_at.

-- name: ReleaseThreadReplyGrant :exec
INSERT INTO thread_reply_grants (thread_id, reply_to, released_at) VALUES (@thread_id, @reply_to, @released_at)
ON CONFLICT (thread_id, reply_to) DO UPDATE SET released_at = MAX(released_at, excluded.released_at);

-- name: GetThreadReplyGrant :one
SELECT released_at FROM thread_reply_grants WHERE thread_id = @thread_id AND reply_to = @reply_to;

-- name: TrimThreadReplyGrants :exec
DELETE FROM thread_reply_grants WHERE released_at < @before;

-- name: DropWaitingThreadReport :exec
DELETE FROM thread_reports WHERE thread_id = @thread_id AND gen = @gen AND phase = '';

-- Consumes a registration only if it is still the given generation.
-- name: DeleteThreadReportGen :execrows
DELETE FROM thread_reports WHERE thread_id = @thread_id AND gen = @gen;

-- Same as DeleteThreadReportGen, returning whom the consumed registration reported to.
-- name: ConsumeThreadReport :one
DELETE FROM thread_reports WHERE thread_id = @thread_id AND gen = @gen RETURNING report_to;

-- A final report was handed to Deliver and waits for omp's ack (M40). Clears any backoff: only the ack (or its failure)
-- decides what happens next, so the periodic retry must not pick it up again.
-- name: MarkThreadReportSent :exec
UPDATE thread_reports SET sent_at = @sent_at, next_at = NULL, phase = @phase, unconfirmed = @unconfirmed,
    reported_at = CASE WHEN CAST(@phase AS TEXT) = 'report' THEN @sent_at ELSE reported_at END
WHERE thread_id = @thread_id AND gen = @gen;

-- name: MarkThreadReportNoted :exec
UPDATE thread_reports SET sent_at = @sent_at, next_at = NULL, phase = 'note', note_key = @note_key WHERE thread_id = @thread_id AND gen = @gen;

-- Moves on to another phase, with a fresh delivery budget.
-- name: SetThreadReportPhase :exec
UPDATE thread_reports SET phase = @phase, attempts = 0, next_at = NULL, sent_at = NULL WHERE thread_id = @thread_id AND gen = @gen;

-- The conversation's transcript has caught up: from here on a missing report counts as unconfirmed at @next_at.
-- name: StartReportChecks :exec
UPDATE thread_reports SET next_at = @next_at WHERE report_to = @report_to AND phase = 'check' AND next_at IS NULL;

-- The conversation follows up on the thread itself: it no longer needs the ones it was already told are unconfirmed.
-- name: DropToldThreadReports :exec
DELETE FROM thread_reports WHERE thread_id = @thread_id AND report_to = @report_to AND phase IN ('noted', 'late');

-- A final report could not be delivered: back off before the next attempt (M40).
-- name: DeferThreadReport :execrows
UPDATE thread_reports SET attempts = attempts + 1, next_at = @next_at, sent_at = NULL, phase = CASE phase WHEN '' THEN 'report' ELSE phase END
WHERE thread_id = @thread_id AND gen = @gen;

-- name: AddReportDrops :exec
INSERT INTO report_drops (report_to, dropped) VALUES (@report_to, @n)
ON CONFLICT (report_to) DO UPDATE SET dropped = dropped + excluded.dropped;

-- name: TakeReportDrops :one
DELETE FROM report_drops WHERE report_to = @report_to RETURNING dropped;

-- Everything past waiting for the turn, except what is backing off.
-- name: ListDueThreadReports :many
SELECT * FROM thread_reports WHERE phase <> '' AND (next_at IS NULL OR next_at <= @now) ORDER BY report_to, requested_at, thread_id;

-- Registrations reporting back to a conversation.
-- name: ListThreadReportsTo :many
SELECT * FROM thread_reports WHERE report_to = @report_to ORDER BY requested_at;

-- Out-of-scope notices: a Space conversation was told that a thread left its scope. 0 rows = already told.
-- name: InsertScopeNotice :execrows
INSERT INTO space_scope_notices (thread_id, conv_id, created_at) VALUES (@thread_id, @conv_id, @created_at)
ON CONFLICT (thread_id, conv_id) DO NOTHING;

-- The thread is within scope again (or the notice could not be delivered): the next departure is announced anew.
-- name: DeleteScopeNotice :exec
DELETE FROM space_scope_notices WHERE thread_id = @thread_id AND conv_id = @conv_id;

-- Detach new_thread schedules from a deleted space (space_id has no FK; cleared by code). A coordinator's schedule
-- (created_by = agent) without a project would otherwise look like a bot's and start bot-only threads (0144):
-- show_in_thread_list = 1 keeps its runs in the thread list as before.
-- name: ClearSpaceSchedules :exec
UPDATE schedules SET space_id = NULL, show_in_thread_list = 1 WHERE space_id = @space_id;

-- Inbound webhooks (M31): at most one per schedule. key_hash is the hex SHA-256 of the key in the URL.

-- name: GetScheduleWebhook :one
SELECT * FROM schedule_webhooks WHERE schedule_id = @schedule_id;

-- name: GetScheduleWebhookByKey :one
SELECT * FROM schedule_webhooks WHERE key_hash = @key_hash;

-- Creates the webhook or replaces its key and signing secret; created_at and last_called_at stay.
-- name: UpsertScheduleWebhook :exec
INSERT INTO schedule_webhooks (schedule_id, key_hash, secret_enc, created_at, rotated_at)
VALUES (@schedule_id, @key_hash, @secret_enc, @created_at, @rotated_at)
ON CONFLICT (schedule_id) DO UPDATE SET key_hash = excluded.key_hash, secret_enc = excluded.secret_enc,
    rotated_at = excluded.rotated_at;

-- name: TouchScheduleWebhook :exec
UPDATE schedule_webhooks SET last_called_at = @last_called_at WHERE schedule_id = @schedule_id;

-- name: DeleteScheduleWebhook :execrows
DELETE FROM schedule_webhooks WHERE schedule_id = @schedule_id;

-- Enabled in-thread schedules (reminders) on a thread (M40 promise check).
-- name: CountEnabledThreadSchedules :one
SELECT COUNT(*) FROM schedules WHERE thread_id = @thread_id AND mode = 'thread' AND enabled = 1;

-- The schedule a run belongs to (tagged deliveries use the run id as the tag).
-- name: GetScheduleOfRun :one
SELECT s.id, s.name, s.self_initiated, s.ends_at, r.trigger FROM schedule_runs r JOIN schedules s ON s.id = r.schedule_id WHERE r.id = @id;

-- Registrations made before @before whose turn has no outcome yet, on a thread that has been at rest since then
-- and with nothing left in the send queue.
-- name: ListRestedThreadReports :many
SELECT r.* FROM thread_reports r JOIN threads t ON t.id = r.thread_id
WHERE r.phase = '' AND r.requested_at < @before
  AND t.state IN ('idle', 'error') AND t.state_changed_at < @before
  AND NOT EXISTS (SELECT 1 FROM thread_sends s WHERE s.thread_id = r.thread_id AND s.tag = r.gen AND s.state NOT IN ('done', 'returned'))
ORDER BY r.requested_at, r.thread_id, r.report_to;

-- name: RecordThreadReportWait :exec
INSERT INTO coord_actions (id, ts, actor_kind, actor_thread_id, origin, action, target_thread_id, summary, ok)
SELECT 'cac_' || substr(r.gen, 5), CAST(@now AS INTEGER), 'agent', r.thread_id, 'auto', 'send_message', r.report_to, CAST(@summary AS TEXT), 1
FROM thread_reports r JOIN thread_recoveries c ON c.thread_id = r.thread_id
WHERE r.thread_id = @thread_id AND r.gen = @gen AND r.phase = ''
  AND c.id = @recovery_id AND c.revision = @revision AND c.due_at IS NOT NULL
ON CONFLICT(id) DO NOTHING;
