-- Owner mentions of other threads (thread://<id>); see 0120_thread_mentions.sql.

-- name: AddThreadMention :exec
INSERT INTO thread_mentions (thread_id, target_id, created_at)
SELECT @thread_id, @target_id, @created_at
WHERE EXISTS (SELECT 1 FROM threads WHERE id = @target_id)
ON CONFLICT (thread_id, target_id) DO NOTHING;

-- name: HasThreadMention :one
SELECT EXISTS (SELECT 1 FROM thread_mentions WHERE thread_id = @thread_id AND target_id = @target_id);
