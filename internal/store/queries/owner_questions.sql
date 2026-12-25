-- Owner question cards (migration 0148): asked by a Space coordinator, settled only by the owner (or withdrawn, expired, closed).

-- name: InsertOwnerQuestion :exec
INSERT INTO owner_questions (id, thread_id, question, options, multi, recommended, created_at, expires_at)
VALUES (@id, @thread_id, @question, @options, @multi, sqlc.narg(recommended), @created_at, @expires_at);

-- name: GetOwnerQuestion :one
SELECT * FROM owner_questions WHERE id = @id;

-- name: CountPendingOwnerQuestions :one
SELECT COUNT(*) FROM owner_questions WHERE thread_id = @thread_id AND state = 'pending';

-- Pending cards of one conversation, oldest first.
-- name: ListPendingOwnerQuestions :many
SELECT * FROM owner_questions WHERE thread_id = @thread_id AND state = 'pending' ORDER BY created_at, id;

-- Pending cards of every Space, oldest first (cards about to be closed by the sweep are left out).
-- name: ListOpenOwnerQuestions :many
SELECT sqlc.embed(q), s.id AS space_id FROM owner_questions q
JOIN threads t ON t.id = q.thread_id JOIN spaces s ON s.id = t.space_id
WHERE q.state = 'pending' AND q.expires_at > @now AND t.archived_at IS NULL
ORDER BY q.created_at, q.id;

-- Compare-and-set out of pending: the end state, the answer and the message to deliver land together. 0 rows = already settled.
-- name: SettleOwnerQuestion :execrows
UPDATE owner_questions SET state = @state, selected = @selected, answer = @answer, reason = @reason,
  settled_at = @settled_at, message = sqlc.narg(message)
WHERE id = @id AND state = 'pending';

-- Pending cards past their expiry, or in a conversation that was archived.
-- name: ListStaleOwnerQuestions :many
SELECT q.id, q.thread_id, CAST(t.archived_at IS NOT NULL AS BOOLEAN) AS archived FROM owner_questions q
JOIN threads t ON t.id = q.thread_id
WHERE q.state = 'pending' AND (q.expires_at <= @now OR t.archived_at IS NOT NULL)
ORDER BY q.created_at, q.id;

-- Messages due for delivery: never sent, backed off long enough, or sent before this process started without an
-- acknowledgement. Archived conversations keep theirs until they are restored.
-- name: ListDueOwnerQuestionMessages :many
SELECT q.id FROM owner_questions q JOIN threads t ON t.id = q.thread_id
WHERE q.message IS NOT NULL AND q.delivered_at IS NULL AND t.archived_at IS NULL
  AND (q.next_at <= @now OR (q.next_at IS NULL AND (q.sent_at IS NULL OR q.sent_at < @booted_at)))
ORDER BY q.settled_at, q.id;

-- Claims one delivery so that only one sender runs at a time. 0 rows = delivered, in flight or backing off.
-- name: ClaimOwnerQuestionMessage :execrows
UPDATE owner_questions SET sent_at = @now, next_at = NULL
WHERE id = @id AND message IS NOT NULL AND delivered_at IS NULL
  AND (next_at <= @now OR (next_at IS NULL AND (sent_at IS NULL OR sent_at < @booted_at)));

-- name: MarkOwnerQuestionDelivered :exec
UPDATE owner_questions SET delivered_at = @delivered_at, next_at = NULL WHERE id = @id;

-- name: DeferOwnerQuestionMessage :exec
UPDATE owner_questions SET next_at = @next_at, attempts = attempts + 1 WHERE id = @id AND delivered_at IS NULL;

-- Whether the conversation's transcript already holds a message starting with this header (redelivery after a crash).
-- name: OwnerQuestionMessageSeen :one
SELECT EXISTS(SELECT 1 FROM entries WHERE thread_id = @thread_id AND type = 'message' AND instr(payload, CAST(@header AS BLOB)) > 0);

-- name: OwnerQuestionMessageOwed :one
SELECT EXISTS (SELECT 1 FROM owner_questions WHERE id = @id AND message IS NOT NULL AND delivered_at IS NULL);
