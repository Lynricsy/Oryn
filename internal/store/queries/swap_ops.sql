-- Orb moves (M37 snapshot swap / rollback; M39 transfer / restore): one row per move of every thread off an orb
-- (migration 0091). Stage changes are guarded by the expected current stage so a concurrent cancel, a restarted
-- recovery loop or an unknown future stage never gets overwritten.

-- name: CreateSwapOp :exec
INSERT INTO swap_ops (id, kind, stage, from_orb_id, to_orb_id, snapshot_id, archive_id, target_provider, target_type,
                      requested_by, created_at, updated_at)
VALUES (@id, @kind, @stage, sqlc.narg(from_orb_id), sqlc.narg(to_orb_id), sqlc.narg(snapshot_id), sqlc.narg(archive_id),
        @target_provider, @target_type, @requested_by, @now, @now);

-- name: AddSwapOpThread :exec
INSERT INTO swap_op_threads (op_id, thread_id) VALUES (@op_id, @thread_id) ON CONFLICT DO NOTHING;

-- name: GetSwapOp :one
SELECT * FROM swap_ops WHERE id = @id;

-- The unfinished move this orb takes part in, as source or target (at most one: partial unique indexes).
-- name: GetActiveSwapOpByOrb :one
SELECT * FROM swap_ops
WHERE finished_at IS NULL AND (from_orb_id = CAST(@orb_id AS TEXT) OR to_orb_id = CAST(@orb_id AS TEXT))
ORDER BY created_at LIMIT 1;

-- name: ListUnfinishedSwapOps :many
SELECT * FROM swap_ops WHERE finished_at IS NULL ORDER BY created_at;

-- Advances an unfinished move from @from_stage to @stage. 0 rows = it moved on, finished or was cancelled meanwhile.
-- name: SetSwapOpStage :execrows
UPDATE swap_ops SET stage = @stage, updated_at = @now
WHERE id = @id AND stage = @from_stage AND finished_at IS NULL;

-- Records the target orb (written in the orb's own insert transaction, orbs.CreateParams.SwapOp).
-- name: SetSwapOpToOrb :execrows
UPDATE swap_ops SET to_orb_id = CAST(@to_orb_id AS TEXT), updated_at = @now WHERE id = @id AND finished_at IS NULL;

-- Records the archive of a transfer (written once its export finished; restore sets it at creation).
-- name: SetSwapOpArchive :execrows
UPDATE swap_ops SET archive_id = CAST(@archive_id AS TEXT), updated_at = @now WHERE id = @id AND finished_at IS NULL;

-- Ends a move in a terminal stage (done | failed | cancelled) from @from_stage; cancel passes 'quiesce'.
-- name: FinishSwapOp :execrows
UPDATE swap_ops
SET stage = @stage, error_code = sqlc.narg(error_code), error = sqlc.narg(error),
    retain_until = sqlc.narg(retain_until), finished_at = CAST(@now AS INTEGER), updated_at = CAST(@now AS INTEGER)
WHERE id = @id AND stage = @from_stage AND finished_at IS NULL;

-- name: ListSwapOpThreads :many
SELECT thread_id FROM swap_op_threads WHERE op_id = @op_id ORDER BY thread_id;

-- The thread was moved off this orb by a completed move: the old orb reporting it is answered foreign_thread
-- (orbd drops it) instead of being kicked.
-- name: ThreadSwappedAway :one
SELECT CAST(EXISTS (
    SELECT 1 FROM swap_op_threads st JOIN swap_ops o ON o.id = st.op_id
    WHERE st.thread_id = @thread_id AND o.from_orb_id = CAST(@orb_id AS TEXT) AND o.stage = 'done'
) AS BOOLEAN);

-- Completed moves whose old orb is past its retention window (NULL = not retained) and not yet handed to DeleteUnused.
-- name: ListExpiredRetainedOrbs :many
SELECT * FROM swap_ops
WHERE stage = 'done' AND from_released_at IS NULL AND from_orb_id IS NOT NULL
  AND (retain_until IS NULL OR retain_until <= CAST(@now AS INTEGER))
ORDER BY finished_at;

-- The latest completed move onto @orb_id whose old orb is still retained (not yet handed to DeleteUnused): the rollback
-- candidate (threads.RollbackSwap, Orb.rollback). The caller checks retain_until against the clock.
-- name: GetRetainedSwapOpByTarget :one
SELECT * FROM swap_ops
WHERE stage = 'done' AND to_orb_id = CAST(@orb_id AS TEXT) AND from_released_at IS NULL AND from_orb_id IS NOT NULL
ORDER BY finished_at DESC LIMIT 1;

-- The orb @to_orb was moved onto is gone: whatever older orb is still retained for it may hold the last copy of its files, so it
-- is kept without a deadline too.
-- name: KeepRetainedFor :exec
UPDATE swap_ops SET retain_until = @keep, updated_at = CAST(@now AS INTEGER)
WHERE stage = 'done' AND to_orb_id = CAST(@to_orb AS TEXT) AND from_released_at IS NULL AND from_orb_id IS NOT NULL;

-- name: MarkFromReleased :execrows
UPDATE swap_ops SET from_released_at = CAST(@now AS INTEGER), updated_at = CAST(@now AS INTEGER)
WHERE id = @id AND from_released_at IS NULL;

-- Orbs taking part in an unfinished move (source or target): idle evaluation leaves them alone.
-- name: ListSwapOrbIDsActive :many
SELECT CAST(from_orb_id AS TEXT) AS orb_id FROM swap_ops WHERE finished_at IS NULL AND from_orb_id IS NOT NULL
UNION
SELECT CAST(to_orb_id AS TEXT) AS orb_id FROM swap_ops WHERE finished_at IS NULL AND to_orb_id IS NOT NULL;

-- Moves every thread still bound to @from_orb to @to_orb; the caller compares the row count with the threads it
-- listed in the same transaction.
-- name: RebindThreadsCAS :execrows
UPDATE threads SET orb_id = CAST(@to_orb AS TEXT), updated_at = @updated_at
WHERE orb_id = CAST(@from_orb AS TEXT);

-- Moves that can still show up as Orb.swap: unfinished ones and those created or finished at or after @since
-- (threads.SwapStates picks per orb; the table is small, one row per move ever made).
-- name: ListRecentSwapOps :many
SELECT * FROM swap_ops
WHERE finished_at IS NULL OR finished_at >= CAST(@since AS INTEGER) OR created_at >= CAST(@since AS INTEGER)
ORDER BY created_at, id;

-- Completed moves whose old orb has not been handed to DeleteUnused yet: Orb.rollback candidates in bulk (the
-- per-orb form is GetRetainedSwapOpByTarget; threads.SwapStates applies the same checks).
-- name: ListRetainedSwapOps :many
SELECT * FROM swap_ops
WHERE stage = 'done' AND from_released_at IS NULL AND from_orb_id IS NOT NULL AND to_orb_id IS NOT NULL
ORDER BY finished_at, id;

-- The snapshot an orb was spawned from was taken by a swap (Orb.snapshotKind = swap).
-- name: IsSwapSnapshot :one
SELECT CAST(EXISTS (SELECT 1 FROM swap_ops WHERE snapshot_id = CAST(@snapshot_id AS TEXT)) AS BOOLEAN);

-- M39 restore: the threads still parked on a workspace archive (orb_id NULL; archived ones included). They all move to
-- the restored orb together.
-- name: ListThreadsByArchive :many
SELECT * FROM threads WHERE workspace_archive_id = CAST(@archive_id AS TEXT) AND orb_id IS NULL ORDER BY id;

-- The newest move tied to a workspace archive (restore: the archive restored; transfer: its relay archive). Thread.workspace
-- reads it to tell saved / restoring / restore_failed apart.
-- name: GetLatestSwapOpByArchive :one
SELECT * FROM swap_ops WHERE archive_id = CAST(@archive_id AS TEXT) ORDER BY created_at DESC, id DESC LIMIT 1;
