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
