-- Thread work states (migration 0089): local facts sampled on the orb plus the verdict checked against the project repo.

-- Record one sample; verdict columns keep their old values until SetThreadWorkVerdict.
-- name: UpsertThreadWorkSample :exec
INSERT INTO thread_work_states (thread_id, head, uncommitted, uncommitted_truncated, boundary, commits, commits_truncated, sampled_at)
VALUES (@thread_id, @head, @uncommitted, @uncommitted_truncated, @boundary, @commits, @commits_truncated, @sampled_at)
ON CONFLICT (thread_id) DO UPDATE SET
    head = excluded.head,
    uncommitted = excluded.uncommitted,
    uncommitted_truncated = excluded.uncommitted_truncated,
    boundary = excluded.boundary,
    commits = excluded.commits,
    commits_truncated = excluded.commits_truncated,
    sampled_at = excluded.sampled_at;

-- Write a verdict; skipped when a newer sample replaced the one it was computed from.
-- name: SetThreadWorkVerdict :execrows
UPDATE thread_work_states SET state = @state, unpushed = @unpushed, checked_at = @checked_at
WHERE thread_id = @thread_id AND sampled_at = @sampled_at;

-- name: DeleteThreadWorkState :exec
DELETE FROM thread_work_states WHERE thread_id = @thread_id;

-- name: GetThreadWorkState :one
SELECT * FROM thread_work_states WHERE thread_id = @thread_id;

-- name: ListThreadWorkStates :many
SELECT * FROM thread_work_states;

-- Sampled threads of a project (re-checked after the project repo changes).
-- name: ListProjectThreadWorkStates :many
SELECT * FROM thread_work_states
WHERE thread_id IN (SELECT id FROM threads WHERE project_id = @project_id);

-- Whether a linked open or merged PR has head as its head commit (fork PRs, squash merges).
-- name: ThreadPullHeadMatches :one
SELECT COUNT(*) FROM thread_pulls tp
JOIN github_pulls gp ON gp.repo_id = tp.repo_id AND gp.number = tp.number
WHERE tp.thread_id = @thread_id AND tp.unlinked = 0 AND gp.state IN ('open', 'merged') AND gp.head_sha = @head;
