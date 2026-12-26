-- Global omp config changed inside an orb, kept (sealed) before the control plane rewrites it (internal/cfgkeep).

-- name: InsertConfigCopy :exec
INSERT INTO config_copies (id, path, kind, outcome, size, content_enc, used_enc, created_at)
VALUES (@id, @path, @kind, @outcome, @size, @content_enc, @used_enc, @created_at);

-- name: AddConfigCopyThread :exec
INSERT INTO config_copy_threads (copy_id, thread_id) VALUES (@copy_id, @thread_id) ON CONFLICT DO NOTHING;

-- name: GetConfigCopy :one
SELECT * FROM config_copies WHERE id = @id;

-- Candidates for "already kept": same path and size, visible to any of the threads.
-- name: ListSameSizeConfigCopies :many
SELECT DISTINCT c.id, c.content_enc FROM config_copies c JOIN config_copy_threads t ON t.copy_id = c.id
WHERE c.path = @path AND c.size = @size AND t.thread_id IN (sqlc.slice(thread_ids))
ORDER BY c.created_at DESC;

-- name: SetConfigCopyOutcome :exec
UPDATE config_copies SET outcome = @outcome, used_enc = @used_enc WHERE id = @id;

-- name: ListThreadConfigCopies :many
SELECT c.id, c.path, c.kind, c.outcome, c.size, c.created_at, c.seen_at
FROM config_copies c JOIN config_copy_threads t ON t.copy_id = c.id
WHERE t.thread_id = @thread_id ORDER BY c.created_at DESC, c.path;

-- name: GetThreadConfigCopy :one
SELECT c.* FROM config_copies c JOIN config_copy_threads t ON t.copy_id = c.id
WHERE t.thread_id = @thread_id AND c.id = @id;

-- name: MarkThreadConfigCopiesSeen :exec
UPDATE config_copies SET seen_at = CAST(@now AS INTEGER)
WHERE seen_at IS NULL AND id IN (SELECT copy_id FROM config_copy_threads WHERE thread_id = @thread_id);

-- name: DeleteThreadConfigCopy :execrows
DELETE FROM config_copies
WHERE id = @id AND id IN (SELECT copy_id FROM config_copy_threads WHERE thread_id = @thread_id);

-- name: InsertConfigApply :exec
INSERT INTO config_applies (id, copy_id, project_id, undo_enc, created_at)
VALUES (@id, @copy_id, @project_id, @undo_enc, @created_at);

-- name: DeleteConfigApply :exec
DELETE FROM config_applies WHERE id = @id;

-- name: GetThreadConfigApply :one
SELECT a.* FROM config_applies a JOIN config_copy_threads t ON t.copy_id = a.copy_id
WHERE t.thread_id = @thread_id AND a.copy_id = @copy_id AND a.id = @id;

-- name: ListThreadConfigApplies :many
SELECT a.id, a.copy_id, a.project_id, p.name AS project_name, a.created_at
FROM config_applies a JOIN config_copy_threads t ON t.copy_id = a.copy_id LEFT JOIN projects p ON p.id = a.project_id
WHERE t.thread_id = @thread_id ORDER BY a.created_at DESC, a.id DESC;

-- Orbs that receive the omp config of a layer (project_id NULL = global) now or at their next wake.
-- name: CountConfigOrbs :one
SELECT count(*) FROM orbs
WHERE sandbox_network IS NULL AND box = 0 AND state NOT IN ('deleting', 'deleted', 'failed')
  AND (CAST(sqlc.narg(project_id) AS TEXT) IS NULL OR project_id = sqlc.narg(project_id));
