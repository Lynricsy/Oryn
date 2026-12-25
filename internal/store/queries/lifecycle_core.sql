-- Lifecycle (jobs / providers / orbs / stats) helper queries.

-- Takes over or renews the provider lease for an instance, atomically: only when no other instance holds an
-- unexpired lease (or the stored provider allows multiple instances). 0 rows = lease held by another instance.
-- name: AcquireProviderLease :execrows
UPDATE providers SET instance_id = @instance_id, lease_until = @lease_until
WHERE id = @id AND disabled_at IS NULL
  AND (instance_id IS NULL OR instance_id = @instance_id OR lease_until IS NULL OR lease_until <= @now OR allow_multiple);

-- Replaces job params (used to scrub the orb token after a spawn job finishes).
-- name: SetJobParams :exec
UPDATE jobs SET params = @params WHERE id = @id;

-- Requeues one specific claim after a failed attempt (fenced by claim_gen).
-- lease_until of a queued job is the earliest time it may be claimed again.
-- name: RequeueFailedJob :execrows
UPDATE jobs SET state = 'queued', claimed_at = NULL, lease_until = @not_before, output = @output, error = @error
WHERE id = @id AND state = 'claimed' AND claim_gen = @claim_gen;

-- Puts one claim back without counting it as a failure: it cannot be done for now, not a fault of the job.
-- delete_snapshot carries an orb only to run after that orb's snapshot job. It has had its turn now, so it lets go of
-- the orb: jobs of one orb run in order, and a deletion that keeps failing must not hold up the orb itself.
-- name: RetryJobLater :execrows
UPDATE jobs SET state = 'queued', attempt = attempt - 1, claimed_at = NULL, lease_until = @not_before, output = @output, error = @error,
    orb_id = CASE WHEN op = 'delete_snapshot' THEN NULL ELSE orb_id END
WHERE id = @id AND state = 'claimed' AND claim_gen = @claim_gen;

-- name: RetryOrbJobsNow :execrows
UPDATE jobs SET lease_until = NULL WHERE orb_id = @orb_id AND state = 'queued' AND lease_until IS NOT NULL;

-- The orb is being deleted or given up: spawn jobs that no provider has taken yet are void.
-- name: CancelQueuedSpawns :exec
UPDATE jobs SET state = 'failed', finished_at = @finished_at, lease_until = NULL, error = CAST(@reason AS TEXT)
WHERE orb_id = @orb_id AND op = 'spawn' AND state = 'queued';

-- name: ListUnfinishedJobsByOrb :many
SELECT * FROM jobs WHERE orb_id = @orb_id AND state IN ('queued', 'claimed') ORDER BY created_at, id;

-- name: OrbEverReady :one
SELECT CAST(EXISTS (SELECT 1 FROM orb_events WHERE orb_id = @orb_id AND to_state = 'ready') AS BOOLEAN);

-- Whether the machine of an orb must be found rather than created: it has been ready before and someone may have used
-- it. Pool orbs (warming, idle, just claimed) hold nothing of the owner yet, so a missing one is simply created again.
-- name: OrbMustExist :one
SELECT CAST(EXISTS (SELECT 1 FROM orb_events e JOIN orbs o ON o.id = e.orb_id
    WHERE e.orb_id = @orb_id AND e.to_state = 'ready' AND o.pool_state IS NULL) AS BOOLEAN);

-- name: ListThreadIDsByOrb :many
SELECT id FROM threads WHERE orb_id = @orb_id ORDER BY created_at, id;

-- name: ListLiveOrbs :many
SELECT * FROM orbs WHERE state <> 'deleted' ORDER BY created_at, id;

-- Like ClaimNextJob, but serialized per orb: skips a job while another job of the same orb is
-- claimed, or an older job of the same orb is still queued (per-orb FIFO). Orb-less jobs never block.
-- Skips jobs that are waiting for a later try (RetryJobLater). A provider that does not understand mustExist would
-- replace a missing machine with an empty one, so it is not given spawn jobs of orbs that have been ready before.
-- Someone is waiting for a spawn, so spawns go first and deletions last. Snapshots and deletions keep the disk busy for
-- minutes: at most two run at a time, which leaves the provider's other workers (it has at least four) to spawn and pause.
-- name: ClaimNextJobSerial :one
UPDATE jobs SET state = 'claimed', attempt = attempt + 1, claim_gen = claim_gen + 1,
    claimed_at = @claimed_at, lease_until = @lease_until, claim_key = @claim_key
WHERE id = (
    SELECT j.id FROM jobs j
    WHERE j.provider_id = @provider_id AND j.state = 'queued'
      AND (j.lease_until IS NULL OR j.lease_until <= @claimed_at)
      AND (j.op <> 'spawn' OR CAST(@must_exist AS BOOLEAN)
           OR NOT EXISTS (SELECT 1 FROM orb_events r JOIN orbs o ON o.id = r.orb_id
                          WHERE r.orb_id = j.orb_id AND r.to_state = 'ready' AND o.pool_state IS NULL))
      AND NOT EXISTS (SELECT 1 FROM jobs c WHERE c.orb_id = j.orb_id AND c.state = 'claimed')
      AND NOT EXISTS (SELECT 1 FROM jobs e WHERE e.orb_id = j.orb_id AND e.state = 'queued'
                      AND (e.created_at < j.created_at OR (e.created_at = j.created_at AND e.id < j.id)))
      AND (j.op NOT IN ('snapshot', 'delete', 'delete_snapshot')
           OR (SELECT COUNT(*) FROM jobs s WHERE s.provider_id = j.provider_id AND s.state = 'claimed'
               AND s.op IN ('snapshot', 'delete', 'delete_snapshot')) < 2)
    ORDER BY CASE j.op WHEN 'spawn' THEN 0 WHEN 'delete' THEN 2 WHEN 'delete_snapshot' THEN 2 ELSE 1 END,
             j.created_at, j.id LIMIT 1
)
RETURNING *;

-- The claim whose response never reached the provider: the same request comes again and gets the same claim back.
-- name: RepeatClaim :one
UPDATE jobs SET lease_until = @lease_until
WHERE provider_id = @provider_id AND state = 'claimed' AND claim_key = @claim_key
RETURNING *;

-- Claims whose key starts with @prefix ("<instance>/" = one provider instance; empty = every claim of the provider).
-- name: ListClaimedJobsByKeyPrefix :many
SELECT * FROM jobs
WHERE provider_id = @provider_id AND state = 'claimed'
  AND substr(claim_key, 1, length(CAST(@prefix AS TEXT))) = CAST(@prefix AS TEXT)
ORDER BY created_at, id;
