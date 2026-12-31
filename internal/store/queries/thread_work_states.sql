-- Thread work states (migrations 0089, 0122): local facts sampled on the orb plus the verdict checked against the project
-- repo, one row per (thread, project): the thread's own project and each linked project mounted on its orb.

-- Record one sample; verdict columns keep their old values until SetThreadWorkVerdict.
-- name: UpsertThreadWorkSample :exec
INSERT INTO thread_work_states (thread_id, project_id, head, branch, uncommitted, uncommitted_truncated, boundary, commits, commits_truncated, sampled_at)
VALUES (@thread_id, @project_id, @head, @branch, @uncommitted, @uncommitted_truncated, @boundary, @commits, @commits_truncated, @sampled_at)
ON CONFLICT (thread_id, project_id) DO UPDATE SET
    head = excluded.head,
    branch = excluded.branch,
    uncommitted = excluded.uncommitted,
    uncommitted_truncated = excluded.uncommitted_truncated,
    boundary = excluded.boundary,
    commits = excluded.commits,
    commits_truncated = excluded.commits_truncated,
    sampled_at = excluded.sampled_at;

-- Write a verdict; skipped when a newer sample replaced the one it was computed from.
-- name: SetThreadWorkVerdict :execrows
UPDATE thread_work_states SET state = @state, unpushed = @unpushed, checked_at = @checked_at
WHERE thread_id = @thread_id AND project_id = @project_id AND sampled_at = @sampled_at;

-- name: DeleteThreadWorkState :exec
DELETE FROM thread_work_states WHERE thread_id = @thread_id AND project_id = @project_id;

-- name: DeleteThreadWorkStates :exec
DELETE FROM thread_work_states WHERE thread_id = @thread_id;

-- name: GetThreadWorkState :one
SELECT * FROM thread_work_states WHERE thread_id = @thread_id AND project_id = @project_id;

-- name: ListThreadWorkStatesByThread :many
SELECT * FROM thread_work_states WHERE thread_id = @thread_id ORDER BY project_id;

-- UI summaries do not need commit lists / boundaries.
-- name: ListThreadWorkStates :many
SELECT thread_id, project_id, state, uncommitted, uncommitted_truncated, unpushed, sampled_at, checked_at
FROM thread_work_states WHERE thread_id IN (SELECT value FROM json_each(CAST(@ids AS TEXT)));

-- name: ListThreadWorkSummariesByThread :many
SELECT thread_id, project_id, state, uncommitted, uncommitted_truncated, unpushed, sampled_at, checked_at
FROM thread_work_states WHERE thread_id = @thread_id ORDER BY project_id;

-- Samples taken against a project's repo (re-checked after the project repo changes), whether the thread belongs to the
-- project or mounts it as a linked repo.
-- name: ListProjectThreadWorkStates :many
SELECT * FROM thread_work_states WHERE project_id = @project_id;

-- Whether a linked open or merged PR has head as its head commit (fork PRs, squash merges).
-- name: ThreadPullHeadMatches :one
SELECT COUNT(*) FROM thread_pulls tp
JOIN github_pulls gp ON gp.repo_id = tp.repo_id AND gp.number = tp.number
WHERE tp.thread_id = @thread_id AND tp.unlinked = 0 AND gp.state IN ('open', 'merged') AND gp.head_sha = @head;
