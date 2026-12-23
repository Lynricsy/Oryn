-- name: ListThreadSends :many
SELECT * FROM thread_sends WHERE thread_id = @thread_id AND (key = @key OR rev = @rev);

-- name: InsertThreadSend :exec
INSERT INTO thread_sends (thread_id, key, rev, created_at) VALUES (@thread_id, @key, @rev, @created_at);

-- name: MarkThreadSend :exec
UPDATE thread_sends SET proc = @proc WHERE thread_id = @thread_id AND key = @key;

-- A resend may only go to the process that already has the message, or anywhere if it was never written out.
-- name: MarkThreadResend :execrows
UPDATE thread_sends SET proc = @proc WHERE thread_id = @thread_id AND key = @key AND proc IN ('', @proc);

-- name: DeleteThreadSend :exec
DELETE FROM thread_sends WHERE thread_id = @thread_id AND key = @key;

-- name: PruneThreadSends :exec
DELETE FROM thread_sends WHERE thread_id = @thread_id AND created_at < @before;
