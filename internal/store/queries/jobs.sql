-- Provider job queue.

-- name: CreateJob :exec
INSERT INTO jobs (id, provider_id, orb_id, op, params, created_at)
VALUES (@id, @provider_id, @orb_id, @op, @params, @created_at);

-- name: GetJob :one
SELECT * FROM jobs WHERE id = @id;

-- Finishes one specific claim (fenced by claim_gen): a late completion of an older claim matches no row.
-- result = JobResult JSON reported by the provider (M11a; NULL when absent).
-- name: FinishJob :one
UPDATE jobs SET state = @state, finished_at = @finished_at, output = @output, error = @error, lease_until = NULL,
    result = sqlc.narg(result)
WHERE id = @id AND state = 'claimed' AND claim_gen = @claim_gen
RETURNING *;

-- name: ListExpiredClaimedJobs :many
SELECT * FROM jobs WHERE state = 'claimed' AND lease_until < @now ORDER BY created_at;

-- name: ListJobsByOrb :many
SELECT * FROM jobs WHERE orb_id = @orb_id ORDER BY created_at, id;

-- name: ListJobs :many
SELECT * FROM jobs
WHERE (CAST(sqlc.narg(state) AS TEXT) IS NULL OR state = CAST(sqlc.narg(state) AS TEXT))
  AND (CAST(sqlc.narg(provider_id) AS TEXT) IS NULL OR provider_id = CAST(sqlc.narg(provider_id) AS TEXT))
ORDER BY created_at, id;

-- The newest job of one orb and op created at or after @since (startup reconcile: only the job of the current state
-- matters, so it never reads the orb's whole history and outputs). mode NULL = any; otherwise params.mode must match
-- (pause stop vs freeze). Served by jobs_orb_op_created.
-- name: LatestOrbJob :one
SELECT * FROM jobs
WHERE orb_id = @orb_id AND op = @op AND created_at >= @since
  AND (CAST(sqlc.narg(mode) AS TEXT) IS NULL OR json_extract(params, '$.mode') = CAST(sqlc.narg(mode) AS TEXT))
ORDER BY created_at DESC, id DESC LIMIT 1;

-- The newest snapshot job of an orb that writes @snapshot_id (fork recovery joins it instead of taking a second
-- snapshot under a new id).
-- name: FindSnapshotJob :one
SELECT * FROM jobs
WHERE orb_id = @orb_id AND op = 'snapshot' AND json_extract(params, '$.snapshotId') = CAST(@snapshot_id AS TEXT)
ORDER BY created_at DESC, id DESC LIMIT 1;

-- Deletes up to @batch terminal jobs finished before @before, oldest first, keeping the ones something still reads:
--   - a project snapshot's gc_job_id (gcRetired checks whether its delete_snapshot finished);
--   - jobs of an orb in a transitional state (startup reconcile replays the job of the current state);
--   - a snapshot job whose id a fork continuation still waits on (threads.fork_op at the snapshot stage).
-- name: PruneFinishedJobs :execrows
DELETE FROM jobs WHERE id IN (
    SELECT j.id FROM jobs j
    WHERE j.finished_at IS NOT NULL AND j.finished_at < @before
      AND j.id NOT IN (SELECT ps.gc_job_id FROM project_snapshots ps WHERE ps.gc_job_id IS NOT NULL)
      AND (j.orb_id IS NULL OR j.orb_id NOT IN (
            SELECT o.id FROM orbs o WHERE o.state IN ('requested', 'spawning', 'waking', 'freezing', 'stopping', 'deleting')))
      AND (j.op <> 'snapshot' OR json_extract(j.params, '$.snapshotId') NOT IN (
            SELECT json_extract(CAST(t.fork_op AS TEXT), '$.snapshotId') FROM threads t
            WHERE length(t.fork_op) > 0 AND json_extract(CAST(t.fork_op AS TEXT), '$.snapshotId') IS NOT NULL))
    ORDER BY j.finished_at LIMIT @batch
);
