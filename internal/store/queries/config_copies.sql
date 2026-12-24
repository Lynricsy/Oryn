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
