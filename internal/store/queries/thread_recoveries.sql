-- name: ListDueThreadRecoveries :many
SELECT thread_id,provider FROM thread_recoveries
WHERE due_at IS NOT NULL AND due_at <= CAST(@now AS INTEGER)
  AND (phase<>'queued' OR since<=CAST(@cutoff AS INTEGER) OR NOT EXISTS (
    SELECT 1 FROM thread_recoveries AS running
    WHERE running.provider=thread_recoveries.provider AND running.window_scope IS thread_recoveries.window_scope
      AND running.phase='resuming' AND running.due_at IS NOT NULL
    GROUP BY running.provider
    HAVING count(*)>=3 OR thread_recoveries.serial OR max(running.serial) OR max(running.progress='answered')=0
  ))
ORDER BY row_number() OVER (PARTITION BY provider ORDER BY since,thread_id),since,thread_id LIMIT @limit;

-- name: GetThreadRecovery :one
SELECT * FROM thread_recoveries WHERE thread_id = ?;

-- name: ListThreadRecoveries :many
SELECT * FROM thread_recoveries WHERE thread_id IN (SELECT value FROM json_each(CAST(@ids AS TEXT)));

-- name: RegisterThreadRecovery :execrows
INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,role,phase,reason,since,due_at,attempt,serial)
SELECT t.id,@id,@file,@entry_id,@provider,@model,t.model_role,@phase,@reason,@since,sqlc.narg(due_at),@attempt,@serial
FROM threads t WHERE t.id=@thread_id AND t.kind='work' AND t.archived_at IS NULL
ON CONFLICT(thread_id) DO UPDATE SET
    id=excluded.id, revision=1, file=excluded.file, entry_id=excluded.entry_id,
    provider=excluded.provider, model=excluded.model, role=excluded.role,
    phase=excluded.phase, reason=excluded.reason, since=excluded.since, due_at=excluded.due_at,
    window_label=NULL,window_ms=NULL,window_scope=NULL,resume_at=NULL,check_at=NULL,
    attempt=excluded.attempt,sent_at=NULL,resent_at=NULL,wake_attempts=0,wake_reason=NULL,progress='none',serial=excluded.serial
WHERE thread_recoveries.file<>excluded.file OR thread_recoveries.entry_id<>excluded.entry_id;

-- name: ClassifyThreadRecovery :execrows
UPDATE thread_recoveries SET revision=revision+1, phase=@phase, reason=@reason,
    window_label=@window_label,window_ms=@window_ms,window_scope=@window_scope,
    resume_at=@resume_at,check_at=@check_at,due_at=@due_at
WHERE thread_id=@thread_id AND id=@id AND revision=@revision AND sent_at IS NULL AND phase<>'stopped';

-- name: ForgetThreadRecovery :exec
DELETE FROM thread_recoveries WHERE thread_id=?;

-- name: StopWaitingRecovery :execrows
DELETE FROM thread_recoveries
WHERE thread_id=@thread_id AND id=@id AND revision=@revision AND due_at IS NOT NULL AND sent_at IS NULL;

-- name: CancelOrbRecoveries :exec
DELETE FROM thread_recoveries WHERE thread_id IN (SELECT id FROM threads WHERE orb_id=@orb_id) AND due_at IS NOT NULL;

-- name: DiscardDisabledRecoveries :exec
DELETE FROM thread_recoveries;

-- name: StopThreadRecovery :execrows
UPDATE thread_recoveries SET phase='stopped',reason=@reason,due_at=NULL,check_at=NULL,revision=revision+1
WHERE thread_id=@thread_id AND id=@id AND revision=@revision AND due_at IS NOT NULL;

-- name: DeferThreadRecovery :execrows
UPDATE thread_recoveries SET due_at=@due_at
WHERE thread_id=@thread_id AND id=@id AND revision=@revision AND due_at IS NOT NULL;

-- name: RunningRecoveries :one
SELECT count(*) AS active, count(CASE WHEN progress='answered' THEN 1 END) AS answered,
    count(CASE WHEN serial THEN 1 END) AS single_file
FROM thread_recoveries WHERE provider=@provider AND window_scope IS sqlc.narg(window_scope)
    AND phase='resuming' AND due_at IS NOT NULL;

-- name: ClaimThreadRecovery :execrows
UPDATE thread_recoveries SET phase=@phase,revision=revision+1,due_at=@due_at,check_at=NULL
WHERE thread_id=@thread_id AND id=@id AND revision=@revision AND due_at<=CAST(@now AS INTEGER)
    AND phase IN ('waiting','queued','resuming');

-- name: RecordRecoverySend :execrows
UPDATE thread_recoveries SET revision=revision+1,due_at=@due_at,
    attempt=attempt+(sent_at IS NULL), resent_at=CASE WHEN sent_at IS NOT NULL THEN CAST(@now AS INTEGER) END,
    sent_at=coalesce(sent_at,CAST(@now AS INTEGER))
WHERE thread_id=@thread_id AND id=@id AND revision=@revision AND phase='resuming'
    AND progress='none' AND resent_at IS NULL;

-- name: RecoveryWakeFailed :execrows
UPDATE thread_recoveries SET revision=revision+1,phase=@phase,reason=@reason,
    wake_attempts=wake_attempts+1,wake_reason=@wake_reason,due_at=@due_at
WHERE thread_id=@thread_id AND id=@id AND revision=@revision AND phase='resuming';

-- name: MarkRecoveryActivity :exec
UPDATE thread_recoveries SET progress='started' WHERE thread_id=? AND phase='resuming'
    AND sent_at IS NOT NULL AND progress='none';

-- name: MarkRecoveryAnswered :exec
UPDATE thread_recoveries SET progress='answered' WHERE thread_id=? AND phase='resuming'
    AND sent_at IS NOT NULL;

-- name: FinishAnsweredRecovery :execrows
DELETE FROM thread_recoveries WHERE thread_id=? AND phase='resuming' AND progress='answered';

-- name: StopRecoveryGroup :many
UPDATE thread_recoveries SET phase='stopped',reason='attempt_limit',due_at=NULL,check_at=NULL,revision=revision+1
WHERE provider=@provider AND window_scope IS sqlc.narg(window_scope) AND due_at IS NOT NULL
    AND phase IN ('waiting','queued') AND resume_at<=CAST(@now AS INTEGER)
RETURNING thread_id;

-- name: SlowRecoveryGroup :exec
UPDATE thread_recoveries SET serial=1,revision=revision+1
WHERE provider=@provider AND window_scope IS sqlc.narg(window_scope) AND due_at IS NOT NULL
    AND phase IN ('waiting','queued') AND serial=0;
