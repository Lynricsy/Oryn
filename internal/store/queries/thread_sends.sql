-- name: ListThreadSends :many
SELECT * FROM thread_sends WHERE thread_id = @thread_id AND (key = @key OR rev = @rev);

-- name: InsertThreadSend :exec
INSERT INTO thread_sends (thread_id, key, rev, created_at) VALUES (@thread_id, @key, @rev, @created_at);

-- name: MarkThreadSend :exec
UPDATE thread_sends SET proc = @proc, written_at = @written_at WHERE thread_id = @thread_id AND key = @key;

-- A resend goes anywhere if the message was never written out; otherwise only to the process that has it, and only while that
-- process still remembers the key: written since @since, with at most @newer messages written after it.
-- name: MarkThreadResend :execrows
UPDATE thread_sends SET proc = @proc, written_at = CASE WHEN thread_sends.proc = '' THEN @written_at ELSE thread_sends.written_at END
WHERE thread_sends.thread_id = @thread_id AND thread_sends.key = @key AND (thread_sends.proc = '' OR (thread_sends.proc = @proc AND thread_sends.written_at >= @since AND (
    SELECT COUNT(*) FROM thread_sends AS n WHERE n.thread_id = @thread_id AND n.proc = @proc AND n.written_at > thread_sends.written_at
) <= CAST(@newer AS INTEGER)));

-- name: DeleteThreadSend :exec
DELETE FROM thread_sends WHERE thread_id = @thread_id AND key = @key;

-- name: PruneThreadSends :exec
DELETE FROM thread_sends WHERE thread_id = @thread_id AND created_at < @before;
