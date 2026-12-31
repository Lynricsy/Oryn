-- Branch cleanups (migration 0206): one row per branch the owner asked to delete, kept so that it can be restored.

-- name: InsertBranchCleanup :exec
INSERT INTO branch_cleanups (project_id, repo_id, run, name, sha, branch, no_thread, outcome, detail, created_at, done_at)
VALUES (@project_id, @repo_id, @run, @name, @sha, @branch, @no_thread, @outcome, @detail, @created_at, @done_at);

-- name: SetBranchCleanupOutcome :exec
UPDATE branch_cleanups SET outcome = CAST(@outcome AS TEXT), detail = @detail, done_at = CAST(@done_at AS INTEGER) WHERE id = @id;

-- Put a branch that GitHub never answered for back in line; an outcome means it is already settled.
-- name: RequeueBranchCleanup :exec
UPDATE branch_cleanups SET outcome = @outcome, detail = @detail, done_at = CASE WHEN CAST(@outcome AS TEXT) IS NULL THEN NULL ELSE CAST(@done_at AS INTEGER) END
WHERE id = @id;

-- A crash or restart leaves rows without an outcome: nothing is deleting them any more.
-- name: InterruptBranchCleanups :exec
UPDATE branch_cleanups SET outcome = 'interrupted', done_at = CAST(@now AS INTEGER) WHERE outcome IS NULL;

-- name: SetBranchCleanupRestored :exec
UPDATE branch_cleanups SET restored = CAST(@restored AS TEXT), restore_detail = @restore_detail WHERE id = @id;

-- name: ListRestoreConflicts :many
SELECT id, name FROM branch_cleanups WHERE project_id = @project_id AND repo_id = @repo_id AND restored = 'exists';

-- name: ClearRestoreConflict :exec
UPDATE branch_cleanups SET restored = NULL, restore_detail = NULL WHERE id = @id AND restored = 'exists';

-- name: GetBranchCleanup :one
SELECT * FROM branch_cleanups WHERE id = @id AND project_id = @project_id;

-- The latest rows of a project, newest run first, in list order inside a run.
-- name: ListBranchCleanups :many
SELECT * FROM (
    SELECT * FROM branch_cleanups WHERE project_id = @project_id ORDER BY id DESC LIMIT @lim
) ORDER BY id;

-- name: ListBranchCleanupRun :many
SELECT * FROM branch_cleanups WHERE project_id = @project_id AND run = @run ORDER BY id;

-- name: HasBranchCleanups :one
SELECT CAST(EXISTS (SELECT 1 FROM branch_cleanups WHERE project_id = @project_id) AS INTEGER);

-- name: ListRestoredBranches :many
SELECT DISTINCT name, sha FROM branch_cleanups WHERE project_id = @project_id AND repo_id = @repo_id AND restored = 'done';

-- ---------- which threads are on a branch ----------

-- Projects that may be the same GitHub repository: bound to it, or not bound to anything yet (the caller compares addresses).
-- name: ListRepoSiblings :many
SELECT id, repo_url, github_repo_id FROM projects
WHERE github_repo_id = sqlc.narg('repo_id') OR (github_repo_id IS NULL AND repo_url <> '');

-- name: ListPullThreads :many
SELECT number, thread_id FROM thread_pulls WHERE repo_id = @repo_id AND unlinked = 0 AND number IN (sqlc.slice('numbers'));

-- Threads linked to pull requests opened from these branches of the repo itself: GitHub lists only the latest few of a branch.
-- name: ListHeadRefThreads :many
SELECT DISTINCT gp.head_ref, tp.thread_id
FROM github_pulls gp CROSS JOIN thread_pulls tp ON tp.repo_id = gp.repo_id AND tp.number = gp.number
WHERE gp.repo_id = @repo_id AND gp.head_ref IN (sqlc.slice('names')) AND gp.same_repo AND tp.unlinked = 0;

-- Every thread that has one of these commits, not just the one credited with it.
-- name: ListThreadsHoldingCommits :many
SELECT DISTINCT tc.sha, tc.thread_id FROM thread_commits tc JOIN threads t ON t.id = tc.thread_id JOIN projects p ON p.id = t.project_id
WHERE p.id IN (sqlc.slice('projects')) AND tc.sha IN (sqlc.slice('shas'));

-- Outlives the push records, which are pruned.
-- name: ListThreadsCreditedWithCommits :many
SELECT DISTINCT sha, CAST(thread_id AS TEXT) AS thread_id FROM repo_commit_threads
WHERE thread_id IS NOT NULL AND project_id IN (sqlc.slice('projects')) AND sha IN (sqlc.slice('shas'));

-- name: ListRepoPushThreads :many
SELECT DISTINCT ref, thread_id FROM repo_pushes WHERE project_id IN (sqlc.slice('projects')) AND ref IN (sqlc.slice('refs'));

-- name: ListThreadsAtBranches :many
SELECT thread_id, CAST(branch AS TEXT) AS branch FROM thread_work_states
WHERE project_id IN (sqlc.slice('projects')) AND branch IN (sqlc.slice('names'));

-- name: ListThreadsAtHeads :many
SELECT thread_id, CAST(head AS TEXT) AS head FROM thread_work_states
WHERE project_id IN (sqlc.slice('projects')) AND head IN (sqlc.slice('shas'));

-- Samples without a branch name: only their commits tell where the thread is.
-- name: ListUnnamedWorkSamples :many
SELECT thread_id, boundary, commits, commits_truncated FROM thread_work_states
WHERE project_id IN (sqlc.slice('projects')) AND branch IS NULL;

-- A verdict older than the sample does not describe it.
-- name: ListWorkSamples :many
SELECT thread_id, branch, uncommitted, CAST(CASE WHEN checked_at >= sampled_at THEN state ELSE 'unknown' END AS TEXT) AS state
FROM thread_work_states WHERE thread_id IN (sqlc.slice('ids')) AND project_id IN (sqlc.slice('projects'));

-- Worktrees Oryn made for runner threads of the project. names is a JSON array, because sqlc
-- drops a slice compared with an expression; it comes first, because sqlc numbers it and the slice after it expands.
-- name: ListProjectWorktreeBranches :many
SELECT id, CAST(json_extract(worktree, '$.branch') AS TEXT) AS branch FROM threads
WHERE json_extract(worktree, '$.branch') IN (SELECT value FROM json_each(CAST(@names AS TEXT)))
    AND worktree IS NOT NULL AND project_id IN (sqlc.slice('projects'));

-- name: ListThreadTitles :many
SELECT id, title, archived_at FROM threads WHERE id IN (sqlc.slice('ids'));
