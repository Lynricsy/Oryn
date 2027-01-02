-- Content that only existed inside an orb, kept sealed by the control plane (internal/keep).

-- name: InsertKeptBlob :exec
INSERT INTO kept_blobs (id, size, sealed) VALUES (@id, @size, @sealed);

-- name: GetKeptBlob :one
SELECT * FROM kept_blobs WHERE id = @id;

-- name: SumKeptBlobs :one
SELECT CAST(COALESCE(SUM(size), 0) AS INTEGER) FROM kept_blobs;

-- Which of the files on disk still have a row.
-- name: ListKeptBlobFiles :many
SELECT id FROM kept_blobs WHERE sealed IS NULL;

-- name: ListKeptFiles :many
SELECT * FROM kept_files WHERE thread_id = @thread_id ORDER BY path;

-- name: GetKeptFile :one
SELECT * FROM kept_files WHERE thread_id = @thread_id AND path = @path;

-- name: UpsertKeptFile :exec
INSERT INTO kept_files (thread_id, path, size, mtime_ms, sha256, updated_at)
VALUES (@thread_id, @path, @size, @mtime_ms, @sha256, @updated_at)
ON CONFLICT (thread_id, path) DO UPDATE SET size = excluded.size, mtime_ms = excluded.mtime_ms, sha256 = excluded.sha256, updated_at = excluded.updated_at, broken = FALSE, not_restored = FALSE;

-- name: SetKeptFileBroken :exec
UPDATE kept_files SET broken = @broken WHERE thread_id = @thread_id AND path = @path AND sha256 = @sha256;

-- name: SetKeptFileNotRestored :exec
UPDATE kept_files SET not_restored = TRUE WHERE thread_id = @thread_id AND path = @path AND sha256 = @sha256;

-- name: NextKeptFilePart :one
SELECT CAST(COALESCE(MAX(n) + 1, 0) AS INTEGER) FROM kept_file_parts WHERE thread_id = @thread_id AND path = @path;

-- The parts a file had before its new ones were added at @before and up.
-- name: DeleteKeptFilePartsBefore :exec
DELETE FROM kept_file_parts WHERE thread_id = @thread_id AND path = @path AND n < @before;

-- name: AppendKeptFilePart :exec
INSERT INTO kept_file_parts (thread_id, path, n, blob_id)
SELECT CAST(@thread_id AS TEXT), CAST(@path AS TEXT), COALESCE(MAX(p.n) + 1, 0), CAST(@blob_id AS TEXT)
FROM kept_file_parts AS p WHERE p.thread_id = @thread_id AND p.path = @path;

-- name: ListKeptFileParts :many
SELECT b.id, b.size FROM kept_file_parts AS p JOIN kept_blobs AS b ON b.id = p.blob_id
WHERE p.thread_id = @thread_id AND p.path = @path ORDER BY p.n;

-- Kept content with the same bytes (a forked session folder, a renamed file): linked instead of stored again.
-- name: FindKeptFile :one
SELECT * FROM kept_files WHERE sha256 = @sha256 AND size = @size AND NOT broken LIMIT 1;

-- Parts whose sealed content is a file under data_dir/kept.
-- name: ListKeptFileBlobsOnDisk :many
SELECT p.path, p.blob_id FROM kept_file_parts AS p JOIN kept_blobs AS b ON b.id = p.blob_id
WHERE p.thread_id = @thread_id AND b.sealed IS NULL;

-- name: ListBrokenKeptFiles :many
SELECT path FROM kept_files WHERE thread_id = @thread_id AND broken;

-- name: DeleteKeptFile :exec
DELETE FROM kept_files WHERE thread_id = @thread_id AND path = @path;

-- name: SumKeptFiles :one
SELECT COUNT(*) AS files, CAST(COALESCE(SUM(size), 0) AS INTEGER) AS bytes, CAST(COALESCE(MAX(updated_at), 0) AS INTEGER) AS updated_at
FROM kept_files WHERE thread_id = @thread_id;

-- name: SetKeptPending :exec
INSERT INTO kept_pending (thread_id, reason, since) VALUES (@thread_id, @reason, @since)
ON CONFLICT (thread_id) DO UPDATE SET reason = excluded.reason WHERE reason <> excluded.reason;

-- name: ClearKeptPending :exec
DELETE FROM kept_pending WHERE thread_id = @thread_id;

-- name: GetKeptPending :one
SELECT * FROM kept_pending WHERE thread_id = @thread_id;

-- Unpushed code, one row per repository of an orb.
-- name: ListKeptRepos :many
SELECT * FROM kept_repos WHERE orb_id = @orb_id ORDER BY path;

-- name: GetKeptRepo :one
SELECT * FROM kept_repos WHERE id = @id;

-- The code of a thread: its orb now, and the orbs it left behind with "continue in a new environment".
-- name: ListThreadKeptRepos :many
SELECT r.* FROM kept_repos AS r JOIN threads AS t ON t.id = @thread_id
WHERE r.orb_id = t.orb_id OR r.orb_id IN (
    SELECT o.from_orb_id FROM swap_ops AS o JOIN swap_op_threads AS st ON st.op_id = o.id
    WHERE st.thread_id = @thread_id AND o.kind = 'renew' AND o.stage = 'done')
ORDER BY r.saved_at DESC, r.path;

-- name: UpsertKeptRepo :exec
INSERT INTO kept_repos (id, orb_id, path, tag, meta, saved_at) VALUES (@id, @orb_id, @path, @tag, @meta, @saved_at)
ON CONFLICT (id) DO UPDATE SET tag = excluded.tag, meta = excluded.meta, saved_at = excluded.saved_at, restored_to = NULL, result = NULL;

-- A repository that is no longer in its orb: the copy stays until the owner deletes it.
-- name: SetKeptRepoGone :exec
UPDATE kept_repos SET gone_at = @gone_at WHERE id = @id;

-- The threads moved to @to_orb with the disk of @from_orb. Repositories that were already gone from that disk exist only
-- as copies, which follow the threads; the old environment is deleted later.
-- name: CarryGoneKeptRepos :exec
UPDATE kept_repos SET orb_id = @to_orb WHERE orb_id = @from_orb AND gone_at IS NOT NULL AND restored_to IS NULL;

-- Changes no row when the code was already recorded as back in @orb_id: of two concurrent requests one is the first, and a
-- late failure does not replace a success.
-- name: SetKeptRepoRestored :execrows
UPDATE kept_repos SET restored_to = @restored_to, result = @result
WHERE id = @id AND restored_to IS NOT @orb_id;

-- name: DeleteKeptRepo :exec
DELETE FROM kept_repos WHERE id = @id;

-- name: ListKeptRepoPacks :many
SELECT p.n, p.oid, b.id, b.size, CAST(b.sealed IS NULL AS BOOLEAN) AS on_disk FROM kept_repo_packs AS p JOIN kept_blobs AS b ON b.id = p.blob_id
WHERE p.repo_id = @repo_id ORDER BY p.n;

-- name: AppendKeptRepoPack :exec
INSERT INTO kept_repo_packs (repo_id, n, oid, blob_id)
SELECT CAST(@repo_id AS TEXT), COALESCE(MAX(p.n) + 1, 0), sqlc.narg(oid), CAST(@blob_id AS TEXT)
FROM kept_repo_packs AS p WHERE p.repo_id = @repo_id;

-- name: DeleteKeptRepoPack :exec
DELETE FROM kept_repo_packs WHERE repo_id = @repo_id AND n = @n;

-- name: SetKeptCodePending :exec
INSERT INTO kept_code_pending (orb_id, reason, since) VALUES (@orb_id, @reason, @since)
ON CONFLICT (orb_id) DO UPDATE SET reason = excluded.reason WHERE reason <> excluded.reason;

-- name: ClearKeptCodePending :exec
DELETE FROM kept_code_pending WHERE orb_id = @orb_id;

-- name: GetKeptCodePending :one
SELECT * FROM kept_code_pending WHERE orb_id = @orb_id;

-- Whether the orb's project, or one with a thread on this orb, turned keeping off. An orb that is about to take over
-- threads has none of its own yet.
-- name: KeepingCodeOff :one
SELECT EXISTS (SELECT 1 FROM projects AS p WHERE p.keep_unpushed = 0 AND (
    p.id = (SELECT o.project_id FROM orbs AS o WHERE o.id = @orb_id)
    OR p.id IN (SELECT t.project_id FROM threads AS t WHERE t.orb_id = @orb_id))) AS off;

-- name: SetProjectKeepUnpushed :exec
UPDATE projects SET keep_unpushed = @keep_unpushed, updated_at = @updated_at WHERE id = @id;

-- name: ListProjectKeptRepos :many
SELECT r.id, CAST(COALESCE((SELECT SUM(b.size) FROM kept_repo_packs AS k JOIN kept_blobs AS b ON b.id = k.blob_id WHERE k.repo_id = r.id), 0) AS INTEGER) AS bytes
FROM kept_repos AS r JOIN orbs AS o ON o.id = r.orb_id WHERE o.project_id = @project_id;

-- What "delete all" would remove, without touching anything stored after meta: on a slow disk reading one of those
-- columns walks the whole encrypted list of every row. away: the environment no longer has this repository, it was
-- deleted, or its threads moved on (whether the code came back with them is in restored_to, read for the shown rows only).
-- name: ListProjectKeptIDs :many
SELECT r.id, CAST(
    NOT EXISTS (SELECT 1 FROM kept_repos AS l WHERE l.orb_id = r.orb_id AND l.path = r.path AND l.gone_at IS NULL AND +l.id = r.id)
    OR o.state = 'deleted'
    OR r.orb_id IN (SELECT w.from_orb_id FROM swap_ops AS w WHERE w.kind = 'renew' AND w.stage = 'done' AND w.from_orb_id IS NOT NULL)
AS BOOLEAN) AS away
FROM kept_repos AS r JOIN orbs AS o ON o.id = r.orb_id WHERE o.project_id = @project_id
ORDER BY away DESC, r.id DESC;

-- name: GetKeptReposByID :many
SELECT r.*, CAST(r.restored_to IS NOT NULL AND EXISTS (
    SELECT 1 FROM orbs AS n WHERE n.id = r.restored_to AND n.state <> 'deleted') AS BOOLEAN) AS back
FROM kept_repos AS r WHERE r.id IN (sqlc.slice('ids'));

-- How many of these copies are not back in an environment that still exists (same test as back in GetKeptReposByID).
-- restored_to is stored after meta, so every copy that was put back costs a walk over its list: only pass the rows that are away.
-- name: CountKeptNotBack :one
SELECT COUNT(*) FROM kept_repos AS r WHERE r.id IN (sqlc.slice('ids')) AND NOT (r.restored_to IS NOT NULL AND EXISTS (
    SELECT 1 FROM orbs AS n WHERE n.id = r.restored_to AND n.state <> 'deleted'));

-- The threads whose code an environment held: the ones on it now, and the ones that moved away from it.
-- name: ListKeptOrbThreads :many
SELECT t.orb_id AS orb_id, t.id FROM threads AS t WHERE t.orb_id IN (sqlc.slice('orbs'))
UNION ALL
SELECT s.from_orb_id, st.thread_id FROM swap_ops AS s JOIN swap_op_threads AS st ON st.op_id = s.id
WHERE s.from_orb_id IN (sqlc.slice('left')) AND s.kind = 'renew' AND s.stage = 'done';

-- name: ListKeptThreads :many
SELECT id, title, agent_role, model_role, model_role_alias FROM threads WHERE id IN (sqlc.slice('ids'));

-- Rows nobody can reach any more. Code of an environment that was left behind stays until it is back in the new one,
-- even when the old environment is deleted first. An environment that was lost and left behind is not deleted with its
-- threads, but its copies go with them. A repository that was already gone from its environment is not in that
-- environment's archive either: its copy stays while threads wait on the archive.
-- name: SweepKeptRepos :exec
DELETE FROM kept_repos WHERE id IN (
    SELECT r.id FROM kept_repos AS r JOIN orbs AS o ON o.id = r.orb_id
    WHERE (o.state = 'deleted' AND r.restored_to IS NOT NULL)
       OR ((o.state = 'deleted' OR EXISTS (SELECT 1 FROM swap_ops AS w WHERE w.from_orb_id = r.orb_id AND w.kind = 'renew' AND w.stage = 'done'))
           AND NOT EXISTS (SELECT 1 FROM threads AS u WHERE u.orb_id = r.orb_id AND o.state <> 'deleted')
           AND NOT (r.gone_at IS NOT NULL AND EXISTS (
               SELECT 1 FROM workspace_archives AS a JOIN threads AS v ON v.workspace_archive_id = a.id WHERE a.orb_id = r.orb_id))
           AND NOT EXISTS (
               SELECT 1 FROM swap_ops AS s JOIN swap_op_threads AS st ON st.op_id = s.id JOIN threads AS t ON t.id = st.thread_id
               WHERE s.from_orb_id = r.orb_id AND s.kind = 'renew' AND s.stage = 'done')));

-- The latest message a person or another agent sent to a thread's main session.
-- name: LastUserMessage :one
SELECT seq, ts, payload FROM entries
WHERE thread_id = @thread_id AND type = 'message' AND stale = 0 AND instr(file, '/') = 0 AND json_extract(payload, '$.message.role') = 'user'
ORDER BY seq DESC LIMIT 1;
