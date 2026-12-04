-- Project snapshot prebuilds (M35). Key = (project_id, provider_id, type), the same key as project_snapshots.

-- name: GetProjectPrebuild :one
SELECT * FROM project_prebuilds WHERE project_id = @project_id AND provider_id = @provider_id AND type = @type;

-- name: ListProjectPrebuildsByProject :many
SELECT sqlc.embed(b), p.name AS provider_name
FROM project_prebuilds b JOIN providers p ON p.id = b.provider_id
WHERE b.project_id = @project_id ORDER BY b.provider_id, b.type;

-- Rows with a build in flight.
-- name: ListRunningProjectPrebuilds :many
SELECT * FROM project_prebuilds WHERE orb_id IS NOT NULL ORDER BY project_id, provider_id, type;

-- Records the baseline the control plane read; seen_at only moves when the target changes (debounce start).
-- name: ObserveProjectPrebuildTarget :exec
INSERT INTO project_prebuilds (project_id, provider_id, type, target_sha, seen_at)
VALUES (@project_id, @provider_id, @type, @target_sha, CAST(@seen_at AS INTEGER))
ON CONFLICT (project_id, provider_id, type) DO UPDATE SET target_sha = excluded.target_sha, seen_at = excluded.seen_at
WHERE project_prebuilds.target_sha <> excluded.target_sha;

-- name: StartProjectPrebuild :exec
INSERT INTO project_prebuilds (project_id, provider_id, type, started_at, started_sha, orb_id)
VALUES (@project_id, @provider_id, @type, CAST(@started_at AS INTEGER), @started_sha, @orb_id)
ON CONFLICT (project_id, provider_id, type) DO UPDATE SET
    started_at = excluded.started_at, started_sha = excluded.started_sha, orb_id = excluded.orb_id;

-- Ends the build of @orb_id. failed = false clears an earlier failure; failed = true puts started_sha into backoff.
-- 0 rows = already ended.
-- name: EndProjectPrebuild :execrows
UPDATE project_prebuilds SET orb_id = NULL,
    failed_sha = CASE WHEN CAST(@failed AS BOOLEAN) THEN started_sha ELSE NULL END,
    backoff_until = sqlc.narg(backoff_until), last_error = sqlc.narg(last_error)
WHERE orb_id = @orb_id;

-- The base-image build of @orb_id ran setup faster than snapshots.min_setup and published nothing.
-- name: MarkProjectPrebuildFast :exec
UPDATE project_prebuilds SET fast_hash = @fast_hash, fast_sha = @fast_sha WHERE orb_id = @orb_id;
