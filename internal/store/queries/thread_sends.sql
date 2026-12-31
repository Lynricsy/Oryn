-- name: ListThreadSends :many
SELECT * FROM thread_sends WHERE thread_id = @thread_id AND (key = @key OR rev = @rev);

-- name: ListThreadSendsByTag :many
SELECT * FROM thread_sends WHERE thread_id = @thread_id AND tag = @tag;

-- name: InsertThreadSend :exec
INSERT INTO thread_sends (thread_id, key, rev, seq, state, frame, attachments, origin, source, tag, peer, created_at)
VALUES (@thread_id, @key, @rev, (SELECT COALESCE(MAX(s.seq), 0) + 1 FROM thread_sends AS s WHERE s.thread_id = @thread_id),
    @state, @frame, @attachments, @origin, @source, @tag, @peer, @created_at);

-- Messages whose text is still kept: not known to have reached the agent. In acceptance order.
-- name: ListOpenThreadSends :many
SELECT * FROM thread_sends WHERE thread_id = @thread_id AND frame IS NOT NULL ORDER BY seq;

-- name: ListThreadsWithOpenSends :many
SELECT thread_id FROM thread_sends WHERE frame IS NOT NULL GROUP BY thread_id ORDER BY MIN(created_at), thread_id;

-- name: GetOpenThreadSend :one
SELECT * FROM thread_sends WHERE thread_id = @thread_id AND key = @key AND frame IS NOT NULL;

-- name: MarkThreadSendWritten :exec
UPDATE thread_sends SET state = 'written', proc = @proc, written_at = @written_at, anchor = @anchor, sha = @sha, stopped = 0
WHERE thread_id = @thread_id AND key = @key AND frame IS NOT NULL;

-- A stop is about to be written while the agent may still be preparing this message.
-- name: MarkThreadSendStopped :exec
UPDATE thread_sends SET stopped = 1 WHERE thread_id = @thread_id AND key = @key AND frame IS NOT NULL;

-- name: SetThreadSendState :exec
UPDATE thread_sends SET state = @state WHERE thread_id = @thread_id AND key = @key AND frame IS NOT NULL;

-- The text goes away with the final state.
-- name: SettleThreadSend :execrows
UPDATE thread_sends SET state = @state, frame = NULL, attachments = '[]' WHERE thread_id = @thread_id AND key = @key AND frame IS NOT NULL;

-- Neither known to have been read nor known not to have been.
-- name: SettleThreadSendUnsure :exec
UPDATE thread_sends SET state = 'returned', unsure = 1, frame = NULL, attachments = '[]' WHERE thread_id = @thread_id AND key = @key AND frame IS NOT NULL;

-- A held message comes back from threads.startup_frames; it takes a new place in the order.
-- name: ReopenThreadSend :execrows
UPDATE thread_sends SET state = 'queued', frame = @frame, attachments = @attachments,
    seq = (SELECT COALESCE(MAX(s.seq), 0) + 1 FROM thread_sends AS s WHERE s.thread_id = @thread_id)
WHERE thread_sends.thread_id = @thread_id AND thread_sends.key = @key AND thread_sends.state = 'held';

-- A message taken back from the agent's queue continues without the redacted images, under the same key.
-- name: ReviveThreadSend :exec
INSERT INTO thread_sends (thread_id, key, rev, seq, state, frame, origin, source, tag, created_at)
VALUES (@thread_id, @key, 0, (SELECT COALESCE(MAX(s.seq), 0) + 1 FROM thread_sends AS s WHERE s.thread_id = @thread_id),
    'queued', @frame, @origin, @source, '', @created_at)
ON CONFLICT (thread_id, key) DO UPDATE SET seq = excluded.seq, state = 'queued', frame = excluded.frame, attachments = '[]', proc = '', written_at = 0;

-- name: CountThreadSendResume :exec
UPDATE thread_sends SET resumes = resumes + 1 WHERE thread_id = @thread_id AND state = 'queued' AND frame IS NOT NULL AND resumes >= 0;

-- The owner stopped the thread before these were written to the agent.
-- name: StopQueuedThreadSends :exec
UPDATE thread_sends SET resumes = -1 WHERE thread_id = @thread_id AND state = 'queued' AND frame IS NOT NULL;

-- Imported from before the upgrade: not something the owner is waiting for.
-- name: ExpireThreadSend :exec
UPDATE thread_sends SET created_at = 0 WHERE thread_id = @thread_id AND key = @key;

-- Paused by the owner and not woken since.
-- name: OrbPausedByOwnerSince :one
SELECT EXISTS (
    SELECT 1 FROM orb_events AS e
    WHERE e.orb_id = @orb_id AND e.ts >= @since AND e.to_state IN ('freezing', 'stopping') AND json_extract(e.detail, '$.reason') = 'manual'
        AND NOT EXISTS (SELECT 1 FROM orb_events AS w WHERE w.orb_id = e.orb_id AND w.id > e.id AND w.to_state = 'waking')
);

-- The owner edited it while it waited in the agent's queue.
-- name: EditThreadSend :exec
UPDATE thread_sends SET frame = @frame, sha = @sha WHERE thread_id = @thread_id AND key = @key AND frame IS NOT NULL;

-- Messages written to the same process after this one: Core remembers a limited number of keys.
-- name: CountThreadSendsWrittenAfter :one
SELECT COUNT(*) FROM thread_sends WHERE thread_id = @thread_id AND proc = @proc AND written_at > @written_at;

-- name: DeleteThreadSend :exec
DELETE FROM thread_sends WHERE thread_id = @thread_id AND key = @key;

-- Answers the agent has read, newest first; tag is the id of the request.
-- name: ListReadAnswers :many
SELECT key, tag FROM thread_sends WHERE thread_id = @thread_id AND key >= 'answer:' AND key < 'answer;' ORDER BY seq DESC LIMIT @limit;

-- Telegram redelivers an unconfirmed update for up to 24 hours, so its keys (tg_*) are kept longer. Thread reports, messages between
-- Spaces and question results (kept_oqs_*) keep their keys until settled to prevent duplicate delivery. Only rows without a body are deleted.
-- name: PruneThreadSends :exec
DELETE FROM thread_sends WHERE thread_sends.thread_id = @thread_id AND frame IS NULL AND state <> 'held'
  AND thread_sends.created_at < CASE WHEN substr(key, 1, 3) = 'tg_' THEN CAST(@telegram_before AS INTEGER) ELSE CAST(@before AS INTEGER) END
  AND NOT EXISTS (SELECT 1 FROM thread_reports AS r WHERE r.report_to = thread_sends.thread_id
    AND thread_sends.key IN (r.gen, r.gen || '_update', r.note_key))
  AND NOT EXISTS (SELECT 1 FROM space_messages AS m WHERE m.id = thread_sends.key AND (m.settled_at IS NULL OR m.unconfirmed = 1))
  AND NOT EXISTS (SELECT 1 FROM owner_questions AS q WHERE thread_sends.key GLOB 'kept_oqs_*'
    AND q.id = substr(thread_sends.key, 6) AND q.thread_id = thread_sends.thread_id AND q.delivered_at IS NULL);

-- Not delivered last time: its sender delivers it again under the same key.
-- name: DeleteReturnedThreadSend :execrows
DELETE FROM thread_sends WHERE thread_id = @thread_id AND key = @key AND state = 'returned' AND unsure = 0;

-- Accepted but not written to the agent yet.
-- name: CountWaitingTaggedSends :one
SELECT COUNT(*) FROM thread_sends WHERE thread_id = @thread_id AND tag = @tag AND state IN ('queued', 'held');
