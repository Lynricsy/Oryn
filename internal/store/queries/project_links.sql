-- Project links and linked-repo mounts (migration 0122).

-- Links of a project with the linked project's fields the API and orb plan need.
-- name: ListProjectLinks :many
SELECT l.project_id, l.linked_project_id, l.mount_name, l.auto_mount, l.note, l.created_at, l.updated_at,
    p.name, p.repo_url, p.hosted, p.base_branch, p.archived_at, p.github_repo_id, p.github_bind_status
FROM project_links l JOIN projects p ON p.id = l.linked_project_id
WHERE l.project_id = @project_id
ORDER BY l.mount_name;

-- Projects that link @linked_project_id.
-- name: ListProjectLinkedBy :many
SELECT l.project_id, l.mount_name, p.name
FROM project_links l JOIN projects p ON p.id = l.project_id
WHERE l.linked_project_id = @linked_project_id
ORDER BY p.name, l.project_id;

-- Auto-mount links of @project_id with the clone fields of the linked project: the linked repositories that project
-- snapshots and warm-pool orbs carry ahead of any thread (seeds).
-- name: ListProjectLinkSeeds :many
SELECT l.linked_project_id AS project_id, l.mount_name, l.note,
    p.name, p.repo_url, p.hosted, p.base_branch, p.shallow_clone, p.github_prev_urls, p.github_gates, p.archived_at,
    p.github_repo_id, p.github_bind_status
FROM project_links l JOIN projects p ON p.id = l.linked_project_id
WHERE l.project_id = @project_id AND l.auto_mount
ORDER BY l.mount_name;

-- name: GetProjectLink :one
SELECT * FROM project_links WHERE project_id = @project_id AND linked_project_id = @linked_project_id;

-- name: CountProjectLinks :one
SELECT COUNT(*) FROM project_links WHERE project_id = @project_id;

-- name: UpsertProjectLink :exec
INSERT INTO project_links (project_id, linked_project_id, mount_name, auto_mount, note, created_at, updated_at)
VALUES (@project_id, @linked_project_id, @mount_name, @auto_mount, @note, @now, @now)
ON CONFLICT (project_id, linked_project_id) DO UPDATE SET
    mount_name = excluded.mount_name,
    auto_mount = excluded.auto_mount,
    note = excluded.note,
    updated_at = excluded.updated_at;

-- name: DeleteProjectLink :execrows
DELETE FROM project_links WHERE project_id = @project_id AND linked_project_id = @linked_project_id;

-- name: InsertOrbRepo :execrows
INSERT INTO orb_repos (orb_id, project_id, mount_name, state, created_at)
VALUES (@orb_id, @project_id, @mount_name, 'pending', @created_at)
ON CONFLICT DO NOTHING;

-- Copy the mount list to a successor orb (fork, swap, restore); the new rows start pending.
-- name: CopyOrbRepos :exec
INSERT INTO orb_repos (orb_id, project_id, mount_name, state, created_at)
SELECT CAST(@to_orb AS TEXT), project_id, mount_name, 'pending', CAST(@now AS INTEGER)
FROM orb_repos WHERE orb_id = CAST(@from_orb AS TEXT)
ON CONFLICT DO NOTHING;

-- name: ListOrbRepos :many
SELECT r.orb_id, r.project_id, r.mount_name, r.state, r.error, r.created_at,
    p.name, p.repo_url, p.hosted, p.base_branch, p.shallow_clone, p.github_prev_urls, p.github_gates, p.archived_at,
    p.github_repo_id, p.github_bind_status
FROM orb_repos r JOIN projects p ON p.id = r.project_id
WHERE r.orb_id = @orb_id
ORDER BY r.mount_name;

-- name: ListThreadOrbRepos :many
SELECT r.orb_id, r.project_id, r.mount_name, r.state, r.error, p.name, p.repo_url, p.hosted, p.base_branch
FROM orb_repos r JOIN projects p ON p.id = r.project_id
WHERE r.orb_id = @orb_id
ORDER BY r.mount_name;

-- name: ListReposForOrbs :many
SELECT r.orb_id, r.project_id, r.mount_name, r.state, r.error, p.name, p.repo_url, p.hosted, p.base_branch
FROM orb_repos r JOIN projects p ON p.id = r.project_id
WHERE r.orb_id IN (SELECT value FROM json_each(CAST(@ids AS TEXT)))
ORDER BY r.orb_id, r.mount_name;

-- name: GetOrbRepoByMount :one
SELECT r.orb_id, r.project_id, r.mount_name, r.state, r.error, r.created_at,
    p.name, p.repo_url, p.hosted, p.base_branch, p.shallow_clone, p.github_prev_urls, p.github_gates, p.archived_at
FROM orb_repos r JOIN projects p ON p.id = r.project_id
WHERE r.orb_id = @orb_id AND r.mount_name = @mount_name;

-- name: CountOrbRepos :one
SELECT COUNT(*) FROM orb_repos WHERE orb_id = @orb_id;

-- name: CountPendingOrbRepos :one
SELECT COUNT(*) FROM orb_repos WHERE orb_id = @orb_id AND state = 'pending';

-- name: SetOrbRepoState :exec
UPDATE orb_repos SET state = @state, error = @error WHERE orb_id = @orb_id AND mount_name = @mount_name;

-- Orbs that mount @project_id (policy invalidation).
-- name: ListOrbIDsByRepoProject :many
SELECT orb_id FROM orb_repos WHERE project_id = @project_id;
