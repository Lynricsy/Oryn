-- M30: agent sandboxes. Live = creating / ready / destroying.
-- M39: purpose restore_check = a control-plane probe that verifies a workspace archive before an orb's disk is deleted;
-- it belongs to no thread (owner_thread_id = '') and is invisible to the owner orb's agent.

-- purpose NULL = 'agent'.
-- name: CreateSandbox :exec
INSERT INTO sandboxes (id, orb_id, owner_orb_id, owner_thread_id, backend, provider_name, type,
                       created_network, network, state, idle_sec, last_active_at, ttl_deadline, hard_deadline, created_at, purpose)
VALUES (@id, @orb_id, @owner_orb_id, @owner_thread_id, @backend, @provider_name, @type,
        @created_network, @network, 'creating', @idle_sec, @last_active_at, sqlc.narg(ttl_deadline), @hard_deadline, @created_at,
        COALESCE(CAST(sqlc.narg(purpose) AS TEXT), 'agent'));

-- name: GetSandbox :one
SELECT * FROM sandboxes WHERE id = @id;

-- name: GetSandboxByOrb :one
SELECT * FROM sandboxes WHERE orb_id = @orb_id;

-- Live rows of an owner orb plus those that ended at or after @since.
-- name: ListSandboxesByOwnerOrb :many
SELECT * FROM sandboxes
WHERE owner_orb_id = @owner_orb_id
  AND (state IN ('creating', 'ready', 'destroying') OR COALESCE(destroyed_at, created_at) >= @since)
ORDER BY created_at;

-- Agent sandboxes only: restore_check probes have no thread (owner_thread_id = '').
-- name: ListSandboxesByThread :many
SELECT * FROM sandboxes
WHERE owner_thread_id = @owner_thread_id AND purpose = 'agent'
  AND (state IN ('creating', 'ready', 'destroying') OR COALESCE(destroyed_at, created_at) >= @since)
ORDER BY created_at;

-- Every live sandbox, restore_check probes included (reconcile).
-- name: ListLiveSandboxes :many
SELECT * FROM sandboxes WHERE state IN ('creating', 'ready', 'destroying') ORDER BY created_at;

-- The owner's list: restore_check probes are control-plane internals and never leave it.
-- name: ListLiveAgentSandboxes :many
SELECT * FROM sandboxes WHERE purpose = 'agent' AND state IN ('creating', 'ready', 'destroying') ORDER BY created_at;

-- Quota counts include 'destroying': the VM disk, tap and slot are only released once the provider's delete succeeds
-- (the row then turns 'destroyed'), so a sandbox whose cleanup keeps failing still holds its share.
-- name: CountLiveSandboxes :one
SELECT COUNT(*) FROM sandboxes WHERE state IN ('creating', 'ready', 'destroying');

-- The per-orb quota counts only the agent's own sandboxes (restore_check probes count toward the total alone).
-- name: CountLiveSandboxesByOwnerOrb :one
SELECT COUNT(*) FROM sandboxes WHERE owner_orb_id = @owner_orb_id AND purpose = 'agent' AND state IN ('creating', 'ready', 'destroying');

-- name: MarkSandboxReady :execrows
UPDATE sandboxes SET state = 'ready', ready_at = @now, last_active_at = @now
WHERE id = @id AND state = 'creating';

-- name: MarkSandboxFailed :execrows
UPDATE sandboxes SET state = 'failed', error = @error, destroy_reason = @reason, destroyed_at = @now
WHERE id = @id AND state = 'creating';

-- name: MarkSandboxDestroying :execrows
UPDATE sandboxes SET state = 'destroying', destroy_reason = @reason
WHERE id = @id AND state IN ('creating', 'ready');

-- name: MarkSandboxDestroyed :execrows
UPDATE sandboxes SET state = 'destroyed', destroyed_at = @now
WHERE id = @id AND state = 'destroying';

-- name: TouchSandbox :exec
UPDATE sandboxes SET last_active_at = @now WHERE id = @id AND state = 'ready';

-- The sandbox network follows the orb's newest succeeded set_network job: one orb's jobs run serially in enqueue order,
-- so that job is what the provider applied last. Written when a set_network job settles and again by the requester;
-- a late requester never overwrites a newer switch. @network applies only when no such job is on record (pruned).
-- name: SetSandboxNetwork :exec
UPDATE sandboxes SET network = COALESCE((
    SELECT json_extract(j.params, '$.network') FROM jobs j
    WHERE j.orb_id = sandboxes.orb_id AND j.op = 'set_network' AND j.state = 'succeeded'
    ORDER BY j.created_at DESC, j.id DESC LIMIT 1), CAST(@network AS TEXT))
WHERE sandboxes.orb_id = CAST(@orb_id AS TEXT);

-- A set_network job of the orb still queued or running: the network is about to change, so a request must not
-- treat the current value as already in effect.
-- name: CountPendingSandboxNetworkJobs :one
SELECT COUNT(*) FROM jobs WHERE orb_id = CAST(@orb_id AS TEXT) AND op = 'set_network' AND state IN ('queued', 'claimed');

-- name: SetSandboxTTL :exec
UPDATE sandboxes SET ttl_deadline = sqlc.narg(ttl_deadline) WHERE id = @id;

-- name: TrimSandboxes :execrows
DELETE FROM sandboxes WHERE state IN ('destroyed', 'failed') AND destroyed_at < @before;

-- Records one more retry of a failed sandbox orb delete and when the next one may run (persistent backoff).
-- name: NoteSandboxDestroyRetry :exec
UPDATE sandboxes SET destroy_attempts = destroy_attempts + 1, destroy_retry_at = @retry_at
WHERE id = @id AND state = 'destroying';
