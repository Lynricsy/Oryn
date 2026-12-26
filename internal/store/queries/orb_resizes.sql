-- name: CreateOrbResize :exec
INSERT INTO orb_resizes (id, orb_id, thread_id, from_type, to_type, reason, state, created_at)
VALUES (@id, @orb_id, @thread_id, @from_type, @to_type, @reason, 'pending', @now);

-- name: GetOrbResize :one
SELECT * FROM orb_resizes WHERE id = @id;

-- name: GetAppliedOrbResize :one
SELECT * FROM orb_resizes WHERE orb_id = @orb_id AND state = 'applied';

-- name: ListOrbResizesByState :many
SELECT * FROM orb_resizes WHERE state = @state ORDER BY created_at;

-- Compare-and-swap on the state; the caller checks the affected rows.
-- name: SetOrbResizeState :execrows
UPDATE orb_resizes SET
    state = @state, error = @error,
    decided_at = COALESCE(sqlc.narg(decided_at), decided_at),
    applied_at = COALESCE(sqlc.narg(applied_at), applied_at),
    finished_at = COALESCE(sqlc.narg(finished_at), finished_at)
WHERE id = @id AND state = @from_state;

-- name: SetOrbResizeBase :exec
UPDATE orb_resizes SET from_type = @from_type WHERE id = @id;

-- name: SetOrbResizeError :exec
UPDATE orb_resizes SET error = @error WHERE id = @id AND state = 'applied';

-- name: SetOrbSpec :exec
UPDATE orbs SET type = @type, cpus = @cpus, memory_mb = @memory_mb WHERE id = @id;

-- The orb is already back to its original type but the row still says applied (the control plane restarted, or the
-- caller went away, while the restore job was running). Skipped while another change is being applied: that one reads
-- this row to learn the original type.
-- name: SettleRestoredOrbResize :execrows
UPDATE orb_resizes SET state = 'restored', finished_at = @finished_at
WHERE orb_resizes.id = @id AND orb_resizes.state = 'applied'
  AND EXISTS (SELECT 1 FROM orbs o WHERE o.id = orb_resizes.orb_id AND o.type = orb_resizes.from_type)
  AND NOT EXISTS (SELECT 1 FROM orb_resizes a WHERE a.orb_id = orb_resizes.orb_id AND a.state = 'applying');

-- The approved size change of an orb has no recorded result yet, or a provider job is still working on its size
-- (a restore has no state of its own; after a control-plane restart its job is the only trace).
-- name: OrbResizeInFlight :one
SELECT CAST(EXISTS (SELECT 1 FROM orb_resizes r WHERE r.orb_id = @orb_id AND r.state = 'applying')
    OR EXISTS (SELECT 1 FROM jobs j WHERE j.orb_id = @orb_id AND j.op = 'resize' AND j.state IN ('queued', 'claimed')) AS BOOLEAN) AS in_flight;

-- name: OrbResizeOpen :one
SELECT CAST(EXISTS (SELECT 1 FROM orb_resizes WHERE orb_id = @orb_id AND state IN ('pending', 'applying')) AS BOOLEAN) AS open;
