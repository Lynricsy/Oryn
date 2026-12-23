-- name: InsertSubagentSteer :exec
INSERT INTO subagent_steers (key, thread_id, subagent_id, message, images, refs, image_refs, created_at)
VALUES (@key, @thread_id, @subagent_id, @message, @images, @refs, @image_refs, @created_at)
ON CONFLICT (key) DO NOTHING;

-- Messages the subagent may still not have read, or whose withdrawal is not finished.
-- name: ListOpenSubagentSteers :many
SELECT * FROM subagent_steers WHERE thread_id = @thread_id AND outcome IN ('', 'removed') AND refs <> '[]' ORDER BY created_at, key;

-- name: HasSubagentSteer :one
SELECT EXISTS (SELECT 1 FROM subagent_steers WHERE key = @key);

-- name: SetSubagentSteerOutcome :exec
UPDATE subagent_steers SET outcome = @outcome, resend_key = @resend_key WHERE key = @key;

-- name: DeleteSubagentSteer :exec
DELETE FROM subagent_steers WHERE key = @key;

-- name: ListSubagentSteers :many
SELECT * FROM subagent_steers WHERE thread_id = @thread_id AND subagent_id = @subagent_id AND outcome NOT IN ('removed', 'resent', 'returned', 'discarded') ORDER BY created_at, key;

-- Messages to subagents that carried images whose copies in the orb may still be there.
-- name: ListUnrevokedSubagentSteers :many
SELECT * FROM subagent_steers WHERE thread_id = @thread_id AND revoked = 0 AND refs <> '[]' ORDER BY created_at, key;

-- name: MarkSubagentSteerRevoked :exec
UPDATE subagent_steers SET revoked = 1 WHERE key = @key;

-- Threads and subagents that were already sent a version some redaction covers, that redaction not being part of it.
-- name: ListSubagentsSentMarked :many
SELECT DISTINCT s.thread_id, s.subagent_id FROM subagent_steers AS s, json_each(s.refs) AS r
JOIN withheld_attachments AS w ON w.ref = r.value AND w.released = 0
WHERE s.outcome NOT IN ('removed', 'resent', 'returned', 'discarded') AND w.mark IN (sqlc.slice('marks')) ORDER BY s.thread_id, s.subagent_id;

-- A message the subagent page still lists.
-- name: GetSubagentSteer :one
SELECT * FROM subagent_steers WHERE key = @key AND thread_id = @thread_id AND subagent_id = @subagent_id AND outcome NOT IN ('removed', 'resent', 'returned', 'discarded');

-- The message a resent one stands for, as the owner wrote it.
-- name: GetReplacedSubagentSteer :one
SELECT * FROM subagent_steers WHERE thread_id = @thread_id AND resend_key = @key AND outcome = 'resent';
