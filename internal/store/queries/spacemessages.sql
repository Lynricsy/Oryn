-- Messages between Space coordinators (delivery bookkeeping; the text lives in the send queue and the transcripts).

-- name: CreateSpaceMessage :exec
INSERT INTO space_messages (id, from_thread, to_thread, needs_reply, created_at)
VALUES (@id, @from_thread, @to_thread, @needs_reply, @created_at);

-- name: GetSpaceMessage :one
SELECT * FROM space_messages WHERE id = @id;

-- Messages to this conversation whose turn has no outcome yet.
-- name: ListUnsettledSpaceMessages :many
SELECT * FROM space_messages WHERE to_thread = @to_thread AND settled_at IS NULL ORDER BY id;

-- 0 rows = already settled.
-- name: SettleSpaceMessage :execrows
UPDATE space_messages SET settled_at = @settled_at WHERE id = @id AND settled_at IS NULL;

-- name: AnswerSpaceMessage :exec
UPDATE space_messages SET answered_at = @answered_at WHERE id = @id AND answered_at IS NULL;

-- name: DeleteSpaceMessage :exec
DELETE FROM space_messages WHERE id = @id;

-- Requests to this conversation whose senders have not been told that no more answers will come.
-- name: ListOpenSpaceRequests :many
SELECT * FROM space_messages WHERE to_thread = @to_thread AND needs_reply = 1 AND closed_at IS NULL ORDER BY from_thread, id;

-- name: CloseSpaceRequests :exec
UPDATE space_messages SET closed_at = @closed_at WHERE to_thread = @to_thread AND closed_at IS NULL;

-- name: DeleteSpaceMessagesTo :exec
DELETE FROM space_messages WHERE to_thread = @to_thread;

-- name: CreateSpaceNotice :exec
INSERT INTO space_notices (id, thread_id, text, created_at) VALUES (@id, @thread_id, @text, @created_at);

-- name: ListSpaceNotices :many
SELECT * FROM space_notices ORDER BY id;

-- name: DeleteSpaceNotice :exec
DELETE FROM space_notices WHERE id = @id;
