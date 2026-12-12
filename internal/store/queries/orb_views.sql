-- Batch inputs are JSON arrays of the requested IDs, not an unbounded number of SQL parameters.
-- name: ListOrbViewThreads :many
SELECT CAST(orb_id AS TEXT) AS orb_id, id FROM threads
WHERE orb_id IN (SELECT value FROM json_each(CAST(@ids AS TEXT))) ORDER BY orb_id, created_at, id;

-- Include runner providers, skip host metrics.
-- name: ListOrbViewProviders :many
SELECT id, name, orb_types FROM providers WHERE id IN (SELECT value FROM json_each(CAST(@ids AS TEXT)));

-- name: ListOrbViewLogins :many
SELECT slot, login FROM github_identities WHERE status = 'ok';

-- name: ListOrbViewRuns :many
SELECT r.id, r.orb_id, r.phase, r.trigger, r.started_at, r.finished_at, r.ok, r.setup_ran, r.error, r.duration_ms,
       r.has_repo_script, r.has_project_script, r.prepared, r.base_commit
FROM json_each(CAST(@ids AS TEXT)) AS o
CROSS JOIN (SELECT 'setup' AS phase UNION ALL SELECT 'resume') AS p
CROSS JOIN orb_setup_runs r ON r.id = (
    SELECT s.id FROM orb_setup_runs s WHERE s.orb_id = o.value AND s.phase = p.phase
    ORDER BY s.finished_at DESC, s.id DESC LIMIT 1
);

-- name: ListOrbViewServices :many
SELECT * FROM orb_services WHERE orb_id IN (SELECT value FROM json_each(CAST(@ids AS TEXT))) ORDER BY orb_id, name;

-- name: ListOrbViewDesktops :many
SELECT * FROM orb_desktops WHERE orb_id IN (SELECT value FROM json_each(CAST(@ids AS TEXT)))
ORDER BY orb_id, screen <> 'main', screen;
