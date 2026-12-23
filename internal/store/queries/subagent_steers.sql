-- name: InsertSubagentSteer :exec
INSERT INTO subagent_steers (key, thread_id, subagent_id, message, refs, image_refs, created_at)
VALUES (@key, @thread_id, @subagent_id, @message, @refs, @image_refs, @created_at);

-- name: ListOpenSubagentSteers :many
SELECT * FROM subagent_steers WHERE thread_id = @thread_id AND settled = 0 ORDER BY created_at, key;

-- name: SettleSubagentSteer :exec
UPDATE subagent_steers SET settled = 1 WHERE key = @key;

-- name: DeleteSubagentSteer :exec
DELETE FROM subagent_steers WHERE key = @key;
