-- One thread's work checked by another model in a throwaway environment (0193).

-- name: InsertThreadCheck :exec
INSERT INTO thread_checks (id, thread_id, state, role, model, thinking_level, focus, cycle, role_alias, created_at)
VALUES (@id, @thread_id, 'preparing', @role, @model, @thinking_level, @focus, @cycle, @role_alias, @created_at);

-- name: GetThreadCheck :one
SELECT * FROM thread_checks WHERE id = @id;

-- name: GetThreadCheckByAgent :one
SELECT * FROM thread_checks WHERE check_thread_id = @check_thread_id;

-- Newest first.
-- name: ListThreadChecks :many
SELECT * FROM thread_checks WHERE thread_id = @thread_id ORDER BY created_at DESC, id DESC;

-- name: ListActiveThreadChecks :many
SELECT * FROM thread_checks WHERE state IN ('preparing', 'running') ORDER BY created_at;

-- name: BeginThreadCheckAttempt :execrows
UPDATE thread_checks SET attempts = attempts + 1, orb_id = NULL WHERE id = @id AND state = 'preparing';

-- name: SetThreadCheckOrb :execrows
UPDATE thread_checks SET orb_id = @orb_id WHERE id = @id AND state = 'preparing';

-- Runs in the transaction that inserts the checking thread, so a check never has a thread without knowing it.
-- name: StartThreadCheck :execrows
UPDATE thread_checks
SET state = 'running', check_thread_id = @check_thread_id, head = @head, snapshot = @snapshot, ready_at = @ready_at
WHERE id = @id AND state = 'preparing';

-- name: MarkThreadCheckAsked :execrows
UPDATE thread_checks SET asked = 1 WHERE id = @id AND state = 'running' AND asked = 0;

-- name: FinishThreadCheck :execrows
UPDATE thread_checks
SET state = @state, reason = @reason, detail = @detail, verdict = @verdict, finished_at = @finished_at
WHERE id = @id AND state IN ('preparing', 'running');

-- name: ClearThreadCheckOrb :exec
UPDATE thread_checks SET orb_id = NULL WHERE orb_id = @orb_id;

-- Environments no running check needs any more: the check ended, moved to another one, or its thread was deleted.
-- @before keeps one whose check has not recorded it yet.
-- name: ListStaleCheckOrbs :many
SELECT o.id FROM orbs o
WHERE o.check_only = 1 AND o.state NOT IN ('deleting', 'deleted') AND o.created_at < @before
  AND NOT EXISTS (SELECT 1 FROM thread_checks c WHERE c.orb_id = o.id AND c.state IN ('preparing', 'running'));

-- Checking conversations whose check is gone (the checked thread was deleted).
-- name: ListOrphanCheckThreads :many
SELECT t.id FROM threads t JOIN orbs o ON o.id = t.orb_id
WHERE o.check_only = 1 AND NOT EXISTS (SELECT 1 FROM thread_checks c WHERE c.check_thread_id = t.id);
