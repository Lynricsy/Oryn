-- Blob metadata and secrets.

-- name: InsertBlob :exec
INSERT INTO blobs (sha256, size, mime, created_at) VALUES (@sha256, @size, @mime, @created_at)
ON CONFLICT (sha256) DO NOTHING;

-- name: GetBlob :one
SELECT * FROM blobs WHERE sha256 = @sha256;

-- Records that a thread's transcript references a blob (triggers clear blobs.unref_at; see migration 0082).
-- name: InsertBlobRef :exec
INSERT INTO blob_refs (sha256, thread_id) VALUES (@sha256, @thread_id) ON CONFLICT DO NOTHING;

-- Orbs of the threads that reference a blob: where a missing blob can be fetched again (on-demand GET backfill).
-- name: ListBlobRefOrbs :many
SELECT DISTINCT CAST(t.orb_id AS TEXT) AS orb_id
FROM blob_refs r JOIN threads t ON t.id = r.thread_id
WHERE r.sha256 = @sha256 AND t.orb_id IS NOT NULL;

-- name: GetBlobGCState :one
SELECT backfill_thread, backfill_seq, backfill_done FROM blob_gc_state WHERE id = 1;

-- name: SetBlobGCState :exec
UPDATE blob_gc_state SET backfill_thread = @backfill_thread, backfill_seq = @backfill_seq, backfill_done = @backfill_done
WHERE id = 1;

-- One page of the reference backfill inside one thread after @after_seq; payload only for rows that mention a blob,
-- so pages without images move almost no bytes. (Paging per thread keeps every page a primary-key seek.)
-- name: ListEntryBlobPayloads :many
SELECT seq, CAST(CASE WHEN instr(payload, 'blob:sha256:') > 0 THEN payload ELSE '' END AS BLOB) AS payload
FROM entries WHERE thread_id = @thread_id AND seq > @after_seq
ORDER BY seq LIMIT @lim;

-- The next thread (in id order) that has entries, for the reference backfill.
-- name: NextEntryThread :one
SELECT thread_id FROM entries WHERE thread_id > @after ORDER BY thread_id LIMIT 1;

-- One page of blob ids after @after (the post-backfill pass that starts the grace clock of never-referenced blobs).
-- name: ListBlobSHAsAfter :many
SELECT sha256 FROM blobs WHERE sha256 > @after ORDER BY sha256 LIMIT @lim;

-- Starts the grace clock of a blob nothing references (no-op when referenced or already counting).
-- name: MarkBlobUnrefIfOrphan :exec
UPDATE blobs SET unref_at = @now
WHERE blobs.sha256 = @sha AND blobs.unref_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM blob_refs r WHERE r.sha256 = blobs.sha256);

-- Blobs unreferenced since before @before, oldest first.
-- name: ListExpiredBlobs :many
SELECT sha256 FROM blobs WHERE unref_at IS NOT NULL AND unref_at < @before ORDER BY unref_at LIMIT @lim;

-- Deletes the row only while it is still unreferenced and past the grace (a concurrent ingest may re-reference it);
-- 0 rows = keep the file.
-- name: DeleteExpiredBlob :execrows
DELETE FROM blobs
WHERE blobs.sha256 = @sha AND blobs.unref_at IS NOT NULL AND blobs.unref_at < @before
  AND NOT EXISTS (SELECT 1 FROM blob_refs r WHERE r.sha256 = blobs.sha256);

-- name: SumBlobBytes :one
SELECT CAST(COALESCE(SUM(size), 0) AS INTEGER) FROM blobs;

-- name: InsertSecret :exec
INSERT INTO secrets (id, project_id, name, mode, secret, value_enc, hosts, created_at, updated_at)
VALUES (@id, sqlc.narg(project_id), @name, @mode, @secret, @value_enc, @hosts, @created_at, @updated_at);

-- Overwrite keeps the id (placeholders already delivered stay valid).
-- name: UpdateSecret :exec
UPDATE secrets SET mode = @mode, secret = @secret, value_enc = @value_enc, hosts = @hosts, updated_at = @updated_at
WHERE id = @id;

-- Global rows only.
-- name: GetSecretByName :one
SELECT * FROM secrets WHERE project_id IS NULL AND name = @name;

-- Placeholder resolution (oryn-ph-<id>) only ever resolves global rows.
-- name: GetSecret :one
SELECT * FROM secrets WHERE id = @id AND project_id IS NULL;

-- Global rows only. The ciphertext is only for the unreadable check in Vault.List; it never leaves the vault.
-- name: ListSecrets :many
SELECT id, name, mode, hosts, value_enc, created_at, updated_at FROM secrets WHERE project_id IS NULL ORDER BY name;

-- name: DeleteSecretByName :execrows
DELETE FROM secrets WHERE project_id IS NULL AND name = @name;

-- name: GetProjectSecret :one
SELECT * FROM secrets WHERE project_id = CAST(@project_id AS TEXT) AND name = @name;

-- Project rows with ciphertext; the caller opens only what it needs.
-- name: ListProjectSecrets :many
SELECT * FROM secrets WHERE project_id = CAST(@project_id AS TEXT) ORDER BY name;

-- name: DeleteProjectSecret :execrows
DELETE FROM secrets WHERE project_id = CAST(@project_id AS TEXT) AND name = @name;

-- Every secret-flagged row (global and project) with its project name, for the known-secret set
-- (share scan, runner screening, owner-memory redaction). Plain project values are not secrets.
-- name: ListSealedSecrets :many
SELECT s.id, s.project_id, s.name, s.value_enc, s.updated_at, p.name AS project_name
FROM secrets s LEFT JOIN projects p ON p.id = s.project_id
WHERE s.secret = 1
ORDER BY s.project_id IS NOT NULL, p.name, s.name;

-- Names and last change of every secret whose value can reach an orb of the given project, for the project
-- snapshot config hash (M11a; never the values): global env-mode secrets, global model keys
-- (omp/models/<key>/apiKey, the omp-home render may downgrade them to environment variables), and that project's
-- env entries, prefixed with "project:" so they never collide with a global name. Pass an empty string for no project.
-- name: ListConfigSecretStamps :many
SELECT CAST(CASE WHEN project_id IS NULL THEN name ELSE 'project:' || name END AS TEXT) AS name, updated_at
FROM secrets
WHERE (project_id IS NULL AND (mode = 'env' OR name LIKE 'omp/models/%/apiKey'))
   OR (project_id = CAST(@project_id AS TEXT) AND mode = 'env')
ORDER BY 1;
