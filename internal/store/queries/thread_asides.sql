-- name: InsertThreadAside :exec
INSERT INTO thread_asides (id, thread_id, send_key, core_id, after_seq, question, created_at)
VALUES (@id, @thread_id, @send_key, @core_id, @after_seq, @question, @created_at);

-- name: UpdateThreadAside :exec
UPDATE thread_asides SET answer = @answer, request = @request, status = @status, handling = @handling WHERE id = @id;

-- name: ListThreadAsides :many
SELECT * FROM thread_asides WHERE thread_id = @thread_id ORDER BY after_seq, created_at, id;

-- name: GetThreadAsideBySend :one
SELECT * FROM thread_asides WHERE thread_id = @thread_id AND send_key = @send_key;

-- name: GetThreadAsideByCore :one
SELECT * FROM thread_asides WHERE thread_id = @thread_id AND core_id = @core_id ORDER BY created_at DESC LIMIT 1;

-- name: GetThreadAside :one
SELECT * FROM thread_asides WHERE thread_id = @thread_id AND id = @id;

-- The owner sends an answered message to the agent after all; only one device can do it.
-- name: ClaimThreadAside :execrows
UPDATE thread_asides SET handling = 'steered' WHERE thread_id = @thread_id AND id = @id AND status = 'done' AND handling = 'none';

-- name: SetThreadAsideHandling :exec
UPDATE thread_asides SET handling = @handling WHERE id = @id;
