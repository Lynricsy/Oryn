-- name: OwnerQuotaRecovery :one
SELECT quota_recovery FROM owner WHERE id=1;

-- name: SetOwnerQuotaRecovery :execrows
UPDATE owner SET quota_recovery=@quota_recovery WHERE id=1;

-- name: HasRecoveryCards :one
SELECT EXISTS(SELECT 1 FROM thread_recoveries);

-- name: DisablePendingRecoveries :many
UPDATE thread_recoveries SET revision=revision+1,phase='stopped',reason='disabled',
    due_at=NULL,check_at=NULL,resume_at=NULL,wake_reason=NULL
WHERE due_at IS NOT NULL AND sent_at IS NULL
RETURNING thread_id;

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
SELECT * FROM thread_recoveries WHERE thread_id = ? AND reason NOT IN ('owner_stopped','owner_took_over','disabled');

-- name: GetRecoveryCard :one
SELECT * FROM thread_recoveries WHERE thread_id = ?;

-- name: MarkRecoveryHistory :execrows
UPDATE thread_recoveries SET phase='stopped',reason=@reason,revision=revision+1,
    check_at=NULL,due_at=NULL,resume_at=NULL,wake_reason=NULL,sent_at=NULL,resent_at=NULL
WHERE thread_id=@thread_id AND reason NOT IN ('model_error','owner_took_over');

-- name: BeginRecoveryAction :execrows
UPDATE thread_recoveries SET id=@new_id,revision=revision+1,phase='waiting',reason=@reason,since=@now,
    attempt=0,serial=FALSE,sent_at=NULL,resent_at=NULL,progress='none',wake_attempts=0,wake_reason=NULL,
    provider=@provider,model=@model,role=@role,
    window_ms=NULL,window_scope=NULL,window_label=NULL,resume_at=@deadline,check_at=NULL,due_at=@deadline
WHERE thread_id=@thread_id AND id=@id AND revision=@revision;

-- name: StartRecoverySelection :execrows
UPDATE thread_recoveries SET revision=revision+1,phase='waiting',reason='model_switching',
    due_at=@deadline,resume_at=NULL,wake_reason=NULL
WHERE thread_id=@thread_id AND id=@id AND revision=@revision AND reason='model_waking'
    AND due_at IS NOT NULL AND sent_at IS NULL;

-- name: ResumeSelectedModel :execrows
UPDATE thread_recoveries SET revision=revision+1,phase='waiting',reason='model_selected',
    provider=@provider,model=@model,role=@role,due_at=@now,resume_at=@now
WHERE thread_id=@thread_id AND id=@id AND reason='model_switching' AND due_at IS NOT NULL;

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
    window_label=CASE WHEN excluded.reason='attempt_limit' THEN window_label END,
    window_ms=CASE WHEN excluded.reason='attempt_limit' THEN window_ms END,
    window_scope=CASE WHEN excluded.reason='attempt_limit' THEN window_scope END,
    resume_at=CASE WHEN excluded.reason='attempt_limit' THEN resume_at END,check_at=NULL,
    attempt=excluded.attempt,sent_at=NULL,resent_at=NULL,wake_attempts=0,wake_reason=NULL,progress='none',serial=excluded.serial
WHERE thread_recoveries.file<>excluded.file OR thread_recoveries.entry_id<>excluded.entry_id;

-- name: ClassifyThreadRecovery :execrows
UPDATE thread_recoveries SET revision=revision+1, phase=@phase, reason=@reason,
    window_label=@window_label,window_ms=@window_ms,window_scope=@window_scope,
    resume_at=@resume_at,check_at=@check_at,due_at=@due_at
WHERE thread_id=@thread_id AND id=@id AND revision=@revision AND sent_at IS NULL AND phase<>'stopped';

-- name: SignalRecoveryCredentials :many
UPDATE thread_recoveries SET revision=revision+1,
    reason=CASE WHEN phase='stopped' THEN 'login_ready' ELSE CAST(@reason AS TEXT) END,
    due_at=CASE WHEN phase<>'stopped' THEN CAST(@now AS INTEGER) END,
    check_at=CASE WHEN phase<>'stopped' THEN CAST(@now AS INTEGER) END,
    phase=CASE WHEN phase='queued' THEN 'waiting' ELSE phase END
WHERE provider=@provider AND sent_at IS NULL AND reason NOT IN ('model_waking','model_switching','model_selected','manual_retry','manual_continue') AND (
    (phase IN ('waiting','queued','checking') AND due_at IS NOT NULL) OR
    (CAST(@login AS BOOLEAN) AND phase='stopped' AND reason='signed_out'))
    AND EXISTS (SELECT 1 FROM threads t WHERE t.id=thread_id AND t.archived_at IS NULL AND t.kind='work')
RETURNING thread_id;

-- name: ListLoginRecoveries :many
SELECT h.thread_id,h.id,h.revision,t.title FROM thread_recoveries h JOIN threads t ON t.id=h.thread_id
WHERE h.provider=@provider AND h.reason='login_ready' AND h.phase='stopped'
    AND t.archived_at IS NULL AND t.kind='work'
ORDER BY h.since,h.thread_id;

-- name: ContinueLoginRecovery :execrows
UPDATE thread_recoveries SET revision=revision+1,phase='waiting',
    reason=CASE WHEN reason IN ('disabled','workspace_saved') THEN 'manual_continue' ELSE 'login_continue' END,
    since=@now,due_at=@now,check_at=@now,resume_at=CASE WHEN reason IN ('disabled','workspace_saved') THEN @now END,
    attempt=0,serial=FALSE,wake_attempts=0,wake_reason=NULL,progress='none'
WHERE provider=@provider AND thread_recoveries.id=@id AND thread_id=@thread_id AND revision=@revision AND sent_at IS NULL
  AND phase='stopped' AND reason IN ('login_ready','login_dismissed','disabled','workspace_saved')
  AND EXISTS (SELECT 1 FROM threads t WHERE t.id=thread_id AND t.archived_at IS NULL AND t.kind='work');

-- name: DismissLoginRecovery :execrows
UPDATE thread_recoveries SET revision=revision+1,reason='login_dismissed'
WHERE provider=@provider AND thread_recoveries.id=@id AND thread_id=@thread_id AND revision=@revision
  AND phase='stopped' AND reason='login_ready'
  AND EXISTS (SELECT 1 FROM threads t WHERE t.id=thread_id AND t.archived_at IS NULL AND t.kind='work');

-- name: ForgetThreadRecovery :exec
DELETE FROM thread_recoveries WHERE thread_id=?;

-- name: StopWaitingRecovery :execrows
UPDATE thread_recoveries SET phase='stopped',reason='owner_stopped',revision=revision+1,
    due_at=NULL,check_at=NULL,resume_at=NULL,wake_reason=NULL
WHERE thread_id=@thread_id AND id=@id AND revision=@revision AND due_at IS NOT NULL AND sent_at IS NULL;

-- name: CancelOrbRecoveries :exec
DELETE FROM thread_recoveries WHERE thread_id IN (SELECT id FROM threads WHERE orb_id=@orb_id) AND due_at IS NOT NULL;

-- name: ResumeUnsentClaims :exec
UPDATE thread_recoveries SET due_at=@now,revision=revision+1,
    reason=CASE WHEN reason='model_switching' THEN 'model_waking' ELSE reason END,
    resume_at=CASE WHEN reason='model_switching' THEN @now ELSE resume_at END
WHERE due_at IS NOT NULL AND sent_at IS NULL AND (phase='resuming' OR reason='model_switching');

-- name: RecoveryMove :one
SELECT o.* FROM swap_op_threads st JOIN swap_ops o ON o.id=st.op_id
WHERE st.thread_id=@thread_id AND o.stage='done' AND o.finished_at>=CAST(@since AS INTEGER)
ORDER BY o.finished_at DESC, o.id DESC LIMIT 1;

-- name: HasDueRecoveries :one
SELECT EXISTS(SELECT 1 FROM thread_recoveries WHERE due_at IS NOT NULL);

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
