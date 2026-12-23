-- name: InsertSubagentSteer :exec
INSERT INTO subagent_steers (key, thread_id, subagent_id, message, images, refs, created_at)
VALUES (@key, @thread_id, @subagent_id, @message, @images, @refs, @created_at);

-- name: DeleteSubagentSteer :exec
DELETE FROM subagent_steers WHERE key = @key;

-- name: ListSubagentSteers :many
SELECT * FROM subagent_steers WHERE thread_id = @thread_id AND subagent_id = @subagent_id ORDER BY created_at, key;

-- Messages to subagents that carried images whose copies in the orb may still be there.
-- name: ListUnrevokedSubagentSteers :many
SELECT * FROM subagent_steers WHERE thread_id = @thread_id AND revoked = 0 AND refs <> '[]' ORDER BY created_at, key;

-- name: MarkSubagentSteerRevoked :exec
UPDATE subagent_steers SET revoked = 1 WHERE key = @key;

-- Threads and subagents that were already sent a version some redaction covers, that redaction not being part of it.
-- name: ListSubagentsSentMarked :many
SELECT DISTINCT s.thread_id, s.subagent_id FROM subagent_steers AS s, json_each(s.refs) AS r
JOIN withheld_attachments AS w ON w.ref = r.value AND w.released = 0
WHERE w.mark IN (sqlc.slice('marks')) ORDER BY s.thread_id, s.subagent_id;
