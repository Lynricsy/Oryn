-- Messages to Space coordinator conversations, held here until the recipient is between turns.

-- name: CreateSpaceMessage :exec
INSERT INTO space_messages (id, kind, from_thread, to_thread, text, created_at)
VALUES (@id, @kind, @from_thread, @to_thread, @text, @created_at);

-- name: GetSpaceMessage :one
SELECT * FROM space_messages WHERE id = @id;

-- Waiting to be handed over, oldest first.
-- name: ListUnsentSpaceMessages :many
SELECT * FROM space_messages WHERE sent_at IS NULL AND settled_at IS NULL ORDER BY id;

-- name: SetSpaceMessageSent :exec
UPDATE space_messages SET sent_at = @sent_at WHERE id = @id;

-- Handed over according to this table, but the process stopped before the send queue recorded it: hand it over again.
-- @since keeps rows whose send records have been pruned out of this.
-- name: ResetLostSpaceMessages :exec
UPDATE space_messages SET sent_at = NULL
WHERE settled_at IS NULL AND sent_at > @since AND NOT EXISTS (SELECT 1 FROM thread_sends s WHERE s.tag = space_messages.id);

-- Handed over to this conversation, with no outcome of its turn yet.
-- name: ListUnsettledSpaceMessages :many
SELECT * FROM space_messages WHERE to_thread = @to_thread AND sent_at IS NOT NULL AND settled_at IS NULL ORDER BY id;

-- Handed over before @sent_before with no outcome yet, and the send queue is done with it.
-- name: ListStuckSpaceMessages :many
SELECT * FROM space_messages m WHERE m.sent_at < @sent_before AND m.settled_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM thread_sends s WHERE s.thread_id = m.to_thread AND s.tag = m.id AND s.state NOT IN ('done', 'returned'))
ORDER BY m.id;

-- 0 rows = already settled.
-- name: SettleSpaceMessage :execrows
UPDATE space_messages SET settled_at = @settled_at, text = '' WHERE id = @id AND settled_at IS NULL;

-- name: AnswerSpaceMessage :exec
UPDATE space_messages SET answered_at = @answered_at WHERE id = @id AND answered_at IS NULL;

-- name: DeleteSpaceMessage :exec
DELETE FROM space_messages WHERE id = @id;

-- What senders must be told about when this conversation goes away: open requests, and messages it has not dealt with.
-- name: ListOpenSpaceMessages :many
SELECT * FROM space_messages
WHERE to_thread = @to_thread AND kind != 'status' AND closed_at IS NULL AND (kind = 'request' OR settled_at IS NULL)
ORDER BY from_thread, id;

-- name: CloseSpaceRequests :exec
UPDATE space_messages SET closed_at = @closed_at, settled_at = COALESCE(settled_at, @closed_at), text = ''
WHERE to_thread = @to_thread AND kind = 'request' AND closed_at IS NULL;

-- name: DeleteSpaceMessagesTo :exec
DELETE FROM space_messages WHERE to_thread = @to_thread AND (kind != 'request' OR CAST(@requests AS BOOLEAN));
