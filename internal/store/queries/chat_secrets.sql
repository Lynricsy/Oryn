-- Chat secrets (pasted credentials referenced as @s:<id>; see migration 0118). Listing never returns ciphertext.

-- name: InsertChatSecret :exec
INSERT INTO chat_secrets (id, scope, project_id, thread_id, label, value_enc, length, created_at, updated_at)
VALUES (@id, @scope, sqlc.narg(project_id), sqlc.narg(thread_id), sqlc.narg(label), @value_enc, @length, @created_at, @updated_at);

-- One secret by its key (scope, project_id, id); project_id NULL for thread / global.
-- name: GetChatSecret :one
SELECT * FROM chat_secrets WHERE scope = @scope AND project_id IS sqlc.narg(project_id) AND id = @id;

-- Overwrite keeps the id (and created_at).
-- name: UpdateChatSecretValue :exec
UPDATE chat_secrets SET value_enc = @value_enc, length = @length, label = sqlc.narg(label), updated_at = @updated_at
WHERE scope = @scope AND project_id IS sqlc.narg(project_id) AND id = @id;

-- name: DeleteChatSecret :execrows
DELETE FROM chat_secrets WHERE scope = @scope AND project_id IS sqlc.narg(project_id) AND id = @id;

-- Reuse candidates of one length: named secrets (the project's, global) and the thread's thread-scoped ones.
-- name: ListChatSecretsOfLength :many
SELECT * FROM chat_secrets
WHERE length = @length
  AND (scope = 'global'
    OR (scope = 'project' AND project_id = sqlc.narg(project_id))
    OR (scope = 'thread' AND thread_id = sqlc.narg(thread_id)));

-- Named secrets for the mention palette / settings: global plus the project's, newest first.
-- name: ListNamedChatSecrets :many
SELECT id, scope, project_id, thread_id, label, length, created_at, updated_at FROM chat_secrets
WHERE scope = 'global' OR (scope = 'project' AND project_id = sqlc.narg(project_id))
ORDER BY updated_at DESC, scope, id;

-- What @s:<id> mentions in a thread's message can resolve to: the thread's own or unbound thread-scoped secrets,
-- the thread's project's, and global ones (the caller picks thread > project > global per id).
-- name: ListChatSecretCandidates :many
SELECT c.* FROM chat_secrets c
WHERE c.id IN (sqlc.slice('ids'))
  AND ((c.scope = 'thread' AND (c.thread_id IS NULL OR c.thread_id = @thread_id))
    OR (c.scope = 'project' AND c.project_id = (SELECT t.project_id FROM threads t WHERE t.id = @thread_id))
    OR c.scope = 'global');

-- Binds an unbound thread-scoped secret to its first thread: 1 row when it was unbound, else 0.
-- name: BindChatSecret :execrows
UPDATE chat_secrets SET thread_id = @thread_id
WHERE scope = 'thread' AND id = @id AND thread_id IS NULL;

-- name: InsertThreadChatSecretRef :exec
INSERT INTO thread_chat_secret_refs (thread_id, secret_id, created_at) VALUES (@thread_id, @secret_id, @created_at)
ON CONFLICT DO NOTHING;

-- Every secret a thread's references resolve to (all candidates; the caller picks thread > project > global per id),
-- in reference order.
-- name: ListThreadChatSecrets :many
SELECT c.id, c.scope, c.project_id, c.value_enc
FROM thread_chat_secret_refs r JOIN chat_secrets c ON c.id = r.secret_id
WHERE r.thread_id = @thread_id
  AND ((c.scope = 'thread' AND c.thread_id = @thread_id)
    OR (c.scope = 'project' AND c.project_id = (SELECT t.project_id FROM threads t WHERE t.id = @thread_id))
    OR c.scope = 'global')
ORDER BY r.created_at, r.secret_id;

-- Thread-scoped secrets created before @before that no thread ever referenced (cleanup, same schedule as unbound attachments).
-- name: DeleteUnboundChatSecretsBefore :execrows
DELETE FROM chat_secrets WHERE scope = 'thread' AND thread_id IS NULL AND created_at < @before;

-- Light existence / project lookup for a thread (chat secret creation).
-- name: GetThreadProjectForChatSecret :one
SELECT project_id FROM threads WHERE id = @id;
