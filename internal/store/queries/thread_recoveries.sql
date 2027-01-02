-- name: ListDueThreadRecoveries :many
SELECT thread_id FROM thread_recoveries
WHERE due_at IS NOT NULL AND due_at <= CAST(@now AS INTEGER)
ORDER BY due_at, since, thread_id LIMIT @limit;

-- name: GetThreadRecovery :one
SELECT * FROM thread_recoveries WHERE thread_id = ?;

-- name: ListThreadRecoveries :many
SELECT * FROM thread_recoveries WHERE thread_id IN (SELECT value FROM json_each(CAST(@ids AS TEXT)));

-- name: RegisterThreadRecovery :execrows
INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,role,phase,reason,since,due_at)
SELECT t.id,@id,@file,@entry_id,@provider,@model,t.model_role,@phase,@reason,@since,sqlc.narg(due_at)
FROM threads t WHERE t.id=@thread_id AND t.kind='work' AND t.archived_at IS NULL
ON CONFLICT(thread_id) DO UPDATE SET
    id=excluded.id, revision=1, file=excluded.file, entry_id=excluded.entry_id,
    provider=excluded.provider, model=excluded.model, role=excluded.role,
    phase=excluded.phase, reason=excluded.reason, since=excluded.since, due_at=excluded.due_at,
    window_label=NULL,window_ms=NULL,window_scope=NULL,resume_at=NULL,check_at=NULL,
    attempt=0,sent_at=NULL,resent_at=NULL,wake_attempts=0,wake_reason=NULL,progress='none',primed=0,serial=0
WHERE thread_recoveries.file<>excluded.file OR thread_recoveries.entry_id<>excluded.entry_id;

-- name: ClassifyThreadRecovery :execrows
UPDATE thread_recoveries SET revision=revision+1, phase=@phase, reason=@reason,
    window_label=@window_label,window_ms=@window_ms,window_scope=@window_scope,
    resume_at=@resume_at,check_at=@check_at,due_at=@due_at
WHERE thread_id=@thread_id AND id=@id AND revision=@revision AND phase='checking';

-- name: ForgetThreadRecovery :exec
DELETE FROM thread_recoveries WHERE thread_id=?;
