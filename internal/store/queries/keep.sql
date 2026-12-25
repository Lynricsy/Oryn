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
