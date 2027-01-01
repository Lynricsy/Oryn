-- name: MarkHeldAttempt :execrows
UPDATE held_answers SET attempted=1 WHERE id=? AND state='sending' AND attempted=0;

-- name: MarkHeldAnswerSent :execrows
UPDATE held_answers SET state='sent',settled_at=@settled_at,body_enc=NULL WHERE id=@id AND state='sending';

-- name: OpenHeldAnswer :one
SELECT id FROM held_answers WHERE thread_id=@thread_id AND request_id=@request_id AND state IN ('held','sending');

-- name: HeldAnswerByKey :one
SELECT * FROM held_answers WHERE key=?;

-- name: GetHeldAnswer :one
SELECT * FROM held_answers WHERE id=?;

-- name: InsertHeldAnswer :execrows
INSERT INTO held_answers(id,thread_id,kind,request_id,notification_id,key,state,body_enc,held_at,send_at)
VALUES(@id,@thread_id,@kind,@request_id,@notification_id,@key,'held',@body_enc,@held_at,@send_at)
ON CONFLICT DO NOTHING;

-- name: ClaimHeldAnswer :execrows
UPDATE held_answers SET state='sending' WHERE id=@id AND state='held' AND send_at<=@now;

-- name: UndoHeldAnswer :execrows
UPDATE held_answers SET state='undone',body_enc=NULL,settled_at=@settled_at WHERE id=@id AND state='held';

-- name: FailHeldAnswer :execrows
UPDATE held_answers SET state='failed',body_enc=NULL,settled_at=@settled_at,reason=@reason WHERE id=@id AND state='sending';

-- name: StopHeldAnswers :many
UPDATE held_answers SET state='failed',body_enc=NULL,settled_at=@settled_at,reason='stopped' WHERE thread_id=@thread_id AND state='held' RETURNING id;

-- name: StopOrbHeldAnswers :exec
UPDATE held_answers SET state='failed',body_enc=NULL,settled_at=@settled_at,reason='stopped'
WHERE thread_id IN (SELECT id FROM threads WHERE orb_id=@orb_id) AND state='held';

-- name: SendHeldNow :exec
UPDATE held_answers SET send_at=@send_at WHERE thread_id=@thread_id AND state='held' AND send_at>@send_at;

-- name: NextHeldAnswer :one
SELECT id,send_at FROM held_answers WHERE state='held' ORDER BY send_at LIMIT 1;

-- name: ActiveHeldAnswers :many
SELECT id,thread_id,request_id,state FROM held_answers WHERE state IN ('held','sending');

-- name: ExpireHeldAnswers :exec
DELETE FROM held_answers WHERE settled_at < @before;

-- name: HeldUIReceipt :one
SELECT EXISTS (SELECT 1 FROM thread_sends WHERE thread_id=@thread_id AND key=@key AND tag=@tag AND state='done');
