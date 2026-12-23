-- name: InsertRecalledMessage :exec
INSERT INTO recalled_messages (key, thread_id, queue_id, proc, message, frame, send_key, created_at)
VALUES (@key, @thread_id, @queue_id, @proc, @message, @frame, @send_key, @created_at);

-- name: ListRecalledMessages :many
SELECT * FROM recalled_messages WHERE thread_id = @thread_id ORDER BY created_at, key;

-- name: DeleteRecalledMessage :exec
DELETE FROM recalled_messages WHERE key = @key;

-- name: MarkRecalledMessageRemoved :exec
UPDATE recalled_messages SET removed = @removed WHERE key = @key;
