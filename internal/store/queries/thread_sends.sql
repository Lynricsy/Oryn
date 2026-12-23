-- name: ListThreadSends :many
SELECT * FROM thread_sends WHERE thread_id = @thread_id AND (key = @key OR rev = @rev);

-- name: InsertThreadSend :exec
INSERT INTO thread_sends (thread_id, key, rev, seq, state, frame, attachments, origin, source, tag, created_at)
VALUES (@thread_id, @key, @rev, (SELECT COALESCE(MAX(s.seq), 0) + 1 FROM thread_sends AS s WHERE s.thread_id = @thread_id),
    @state, @frame, @attachments, @origin, @source, @tag, @created_at);

-- Messages whose text is still kept: not known to have reached the agent. In acceptance order.
-- name: ListOpenThreadSends :many
SELECT * FROM thread_sends WHERE thread_id = @thread_id AND frame IS NOT NULL ORDER BY seq;

-- name: ListThreadsWithOpenSends :many
SELECT DISTINCT thread_id FROM thread_sends WHERE frame IS NOT NULL;

-- name: GetOpenThreadSend :one
SELECT * FROM thread_sends WHERE thread_id = @thread_id AND key = @key AND frame IS NOT NULL;

-- name: MarkThreadSendWritten :exec
UPDATE thread_sends SET state = 'written', proc = @proc, written_at = @written_at, anchor = @anchor, sha = @sha
WHERE thread_id = @thread_id AND key = @key AND frame IS NOT NULL;

-- name: SetThreadSendState :exec
UPDATE thread_sends SET state = @state WHERE thread_id = @thread_id AND key = @key AND frame IS NOT NULL;

-- The text goes away with the final state.
-- name: SettleThreadSend :execrows
UPDATE thread_sends SET state = @state, frame = NULL, attachments = '[]' WHERE thread_id = @thread_id AND key = @key AND frame IS NOT NULL;

-- A held message comes back from threads.startup_frames; it takes a new place in the order.
-- name: ReopenThreadSend :execrows
UPDATE thread_sends SET state = 'queued', frame = @frame, attachments = @attachments,
    seq = (SELECT COALESCE(MAX(s.seq), 0) + 1 FROM thread_sends AS s WHERE s.thread_id = @thread_id)
WHERE thread_sends.thread_id = @thread_id AND thread_sends.key = @key AND thread_sends.state = 'held';

-- The owner edited it while it waited in the agent's queue.
-- name: EditThreadSend :exec
UPDATE thread_sends SET frame = @frame, sha = @sha WHERE thread_id = @thread_id AND key = @key AND frame IS NOT NULL;

-- Messages written to the same process after this one: Core remembers a limited number of keys.
-- name: CountThreadSendsWrittenAfter :one
SELECT COUNT(*) FROM thread_sends WHERE thread_id = @thread_id AND proc = @proc AND written_at > @written_at;

-- name: DeleteThreadSend :exec
DELETE FROM thread_sends WHERE thread_id = @thread_id AND key = @key;

-- name: PruneThreadSends :exec
DELETE FROM thread_sends WHERE thread_id = @thread_id AND created_at < @before AND frame IS NULL AND state <> 'held';
