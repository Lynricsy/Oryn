-- name: InsertSentImages :execrows
INSERT INTO sent_images (key, thread_id, agent, proc, message, refs, image_refs, origin, source, outcome, created_at)
VALUES (@key, @thread_id, @agent, @proc, @message, @refs, @image_refs, @origin, @source, @outcome, @created_at)
ON CONFLICT (key) DO NOTHING;

-- name: ListSentImages :many
SELECT * FROM sent_images WHERE thread_id = @thread_id ORDER BY created_at, key;

-- name: CountPendingSentImages :one
SELECT COUNT(*) FROM sent_images WHERE thread_id = @thread_id AND outcome = 'pending';

-- name: BindSentImages :exec
UPDATE sent_images SET queue_id = @queue_id, hashes = @hashes, refs = @refs WHERE key = @key;

-- name: MarkSentImagesTaken :exec
UPDATE sent_images SET taken = 1 WHERE key = @key;

-- name: SetSentImagesOutcome :exec
UPDATE sent_images SET outcome = @outcome, message = @message WHERE key = @key;

-- name: DeleteSentImages :exec
DELETE FROM sent_images WHERE key = @key;

-- The session settled: nothing is queued any more.
-- name: DeleteSettledSentImages :exec
DELETE FROM sent_images WHERE thread_id = @thread_id AND agent = '' AND outcome IN ('', 'seen');

-- The Core process that accepted them exited.
-- name: OrphanSentImages :exec
UPDATE sent_images SET proc = '-' WHERE thread_id = @thread_id AND agent = '';

-- name: DismissSentImages :execrows
UPDATE sent_images SET outcome = 'seen', message = '' WHERE key = @key AND thread_id = @thread_id AND outcome IN ('read', 'unknown');

-- Messages handed to an agent with an image that is now withheld, one row per image.
-- name: ListRecallImages :many
SELECT s.key, s.agent, s.message, s.outcome, s.created_at, s.image_refs, CAST(r.value AS TEXT) AS ref, CAST(COALESCE(a.name, f.name, '') AS TEXT) AS name
FROM sent_images AS s
JOIN json_each(s.refs) AS r
LEFT JOIN attachments AS a ON a.id = r.value
LEFT JOIN assistant_files AS f ON f.id = r.value
WHERE s.thread_id = @thread_id AND s.outcome IN ('pending', 'read', 'unknown')
AND EXISTS (SELECT 1 FROM withheld_attachments AS w WHERE w.ref = r.value AND w.released = 0)
ORDER BY s.created_at, s.key, r.key;

-- Threads whose agent or subagent took a message with this file and whose outcome is not settled yet (a library file is used by many).
-- name: ListThreadsSentRef :many
SELECT i.thread_id FROM sent_images AS i, json_each(i.refs) AS r WHERE r.value = CAST(@ref AS TEXT)
UNION SELECT s.thread_id FROM subagent_steers AS s, json_each(s.refs) AS q WHERE q.value = CAST(@ref AS TEXT) AND s.outcome IN ('', 'removed')
UNION SELECT c.thread_id FROM orb_attachment_copies AS c WHERE c.ref = CAST(@ref AS TEXT) AND c.state < 2;
