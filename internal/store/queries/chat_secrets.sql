-- Chat secrets (pasted credentials referenced as @s:<id>; see migration 0118). Listing reads the ciphertext only for the unreadable check.
-- A thread is untrusted when threads.untrusted or its orb's orbs.untrusted is set; untrusted threads only resolve
-- thread-scoped secrets pasted in that very thread (pasted = 1 and bound to it).
-- A Space's coordinator thread has no project of its own (threads.project_id is NULL): its project is spaces.project_id.

-- name: InsertChatSecret :exec
INSERT INTO chat_secrets (id, scope, project_id, thread_id, label, pasted, value_enc, length, created_at, updated_at)
VALUES (@id, @scope, sqlc.narg(project_id), sqlc.narg(thread_id), sqlc.narg(label), @pasted, @value_enc, @length, @created_at, @updated_at);

-- One secret by its key (scope, project_id, id); project_id NULL for thread / global.
-- name: GetChatSecret :one
SELECT * FROM chat_secrets WHERE scope = @scope AND project_id IS sqlc.narg(project_id) AND id = @id;

-- Overwrite keeps the id (and created_at).
-- name: UpdateChatSecretValue :exec
UPDATE chat_secrets SET value_enc = @value_enc, length = @length, label = sqlc.narg(label), updated_at = @updated_at
WHERE scope = @scope AND project_id IS sqlc.narg(project_id) AND id = @id;

-- name: DeleteChatSecret :execrows
DELETE FROM chat_secrets WHERE scope = @scope AND project_id IS sqlc.narg(project_id) AND id = @id;

-- Every row with one id (all scopes / projects): working out which threads a deletion affects.
-- name: ListChatSecretsByID :many
SELECT scope, project_id, thread_id, pasted FROM chat_secrets WHERE id = @id;

-- Threads that reference an id, with their project (their own, else the Space's they coordinate) and trust.
-- name: ListChatSecretRefThreads :many
SELECT r.thread_id, t.project_id, s.project_id AS space_project_id, CAST(t.untrusted OR COALESCE(o.untrusted, 0) AS BOOLEAN) AS untrusted
FROM thread_chat_secret_refs r JOIN threads t ON t.id = r.thread_id LEFT JOIN orbs o ON o.id = t.orb_id
  LEFT JOIN spaces s ON s.thread_id = t.id
WHERE r.secret_id = @secret_id
ORDER BY r.thread_id;

-- name: DeleteThreadChatSecretRef :exec
DELETE FROM thread_chat_secret_refs WHERE thread_id = @thread_id AND secret_id = @secret_id;

-- Reuse candidates of one length: named secrets (the project's, global) and the thread's thread-scoped ones.
-- name: ListChatSecretsOfLength :many
SELECT * FROM chat_secrets
WHERE length = @length
  AND (scope = 'global'
    OR (scope = 'project' AND project_id = sqlc.narg(project_id))
    OR (scope = 'thread' AND thread_id = sqlc.narg(thread_id)));

-- Named secrets for the mention palette / settings: global plus the project's, newest first.
-- name: ListNamedChatSecrets :many
SELECT id, scope, project_id, thread_id, label, value_enc, length, created_at, updated_at FROM chat_secrets
WHERE scope = 'global' OR (scope = 'project' AND project_id = sqlc.narg(project_id))
ORDER BY updated_at DESC, scope, id;

-- Every named secret (global and all projects) with its ciphertext: masking text shown to a Space coordinator.
-- name: ListNamedChatSecretValues :many
SELECT id, scope, project_id, value_enc FROM chat_secrets
WHERE scope <> 'thread'
ORDER BY id, scope, project_id;

-- What @s:<id> mentions in a thread's message can resolve to: the thread's own or unbound thread-scoped secrets,
-- the thread's project's, and global ones (the caller picks thread > project > global per id). An untrusted thread
-- gets only the thread-scoped secrets pasted in it.
-- name: ListChatSecretCandidates :many
-- The slice comes last: SQLite numbers the expanded plain `?` after the highest earlier index, so @thread_id stays ?1.
SELECT c.* FROM chat_secrets c
WHERE ((c.scope = 'thread' AND (c.thread_id IS NULL OR c.thread_id = @thread_id))
    OR (c.scope = 'project' AND c.project_id = (SELECT COALESCE(t.project_id, s.project_id) FROM threads t LEFT JOIN spaces s ON s.thread_id = t.id WHERE t.id = @thread_id))
    OR c.scope = 'global')
  AND ((c.scope = 'thread' AND c.thread_id = @thread_id AND c.pasted)
    OR NOT (SELECT t.untrusted OR COALESCE(o.untrusted, 0) FROM threads t LEFT JOIN orbs o ON o.id = t.orb_id WHERE t.id = @thread_id))
  AND c.id IN (sqlc.slice('ids'));

-- Binds an unbound thread-scoped secret to its first thread: 1 row when it was unbound, else 0.
-- name: BindChatSecret :execrows
UPDATE chat_secrets SET thread_id = @thread_id
WHERE scope = 'thread' AND id = @id AND thread_id IS NULL;

-- Run before a Space leaves its project (it switches, unbinds, or the project is deleted), in the same transaction. Drops
-- the coordinator thread's references that resolve to a secret of that project, those that resolve to nothing, and those a
-- same-named secret of the next project (@next_project_id; NULL = none) would take over from a global one: a secret of the
-- next project must not reach the coordinator until the owner references it again. References to the thread's own secrets,
-- and to global ones that keep resolving to the same secret, stay.
-- name: DropSpaceProjectSecretRefs :exec
DELETE FROM thread_chat_secret_refs
WHERE thread_id = (SELECT sp.thread_id FROM spaces sp WHERE sp.id = @space_id)
  AND NOT EXISTS (SELECT 1 FROM chat_secrets c
                  WHERE c.id = thread_chat_secret_refs.secret_id AND c.scope = 'thread' AND c.thread_id = thread_chat_secret_refs.thread_id)
  AND (EXISTS (SELECT 1 FROM chat_secrets c JOIN spaces sp ON sp.project_id = c.project_id
               WHERE sp.id = @space_id AND c.scope = 'project' AND c.id = thread_chat_secret_refs.secret_id)
    OR EXISTS (SELECT 1 FROM chat_secrets c
               WHERE c.scope = 'project' AND c.project_id = CAST(sqlc.narg(next_project_id) AS TEXT) AND c.id = thread_chat_secret_refs.secret_id)
    OR NOT EXISTS (SELECT 1 FROM chat_secrets c WHERE c.scope = 'global' AND c.id = thread_chat_secret_refs.secret_id));

-- name: InsertThreadChatSecretRef :exec
INSERT INTO thread_chat_secret_refs (thread_id, secret_id, created_at) VALUES (@thread_id, @secret_id, @created_at)
ON CONFLICT DO NOTHING;

-- Every secret a thread's references resolve to (all candidates; the caller picks thread > project > global per id),
-- in reference order. An untrusted thread gets only the thread-scoped secrets pasted in it.
-- name: ListThreadChatSecrets :many
SELECT c.id, c.scope, c.project_id, c.value_enc
FROM thread_chat_secret_refs r JOIN chat_secrets c ON c.id = r.secret_id
WHERE r.thread_id = @thread_id
  AND ((c.scope = 'thread' AND c.thread_id = @thread_id)
    OR (c.scope = 'project' AND c.project_id = (SELECT COALESCE(t.project_id, s.project_id) FROM threads t LEFT JOIN spaces s ON s.thread_id = t.id WHERE t.id = @thread_id))
    OR c.scope = 'global')
  AND ((c.scope = 'thread' AND c.pasted)
    OR NOT (SELECT t.untrusted OR COALESCE(o.untrusted, 0) FROM threads t LEFT JOIN orbs o ON o.id = t.orb_id WHERE t.id = @thread_id))
ORDER BY r.created_at, r.secret_id;

-- Thread-scoped secrets created before @before that no thread ever referenced (cleanup, same schedule as unbound attachments).
-- name: DeleteUnboundChatSecretsBefore :execrows
DELETE FROM chat_secrets WHERE scope = 'thread' AND thread_id IS NULL AND created_at < @before;

-- A thread's project (its own, else the Space's it coordinates) and trust (chat secret creation).
-- name: GetThreadForChatSecret :one
SELECT t.project_id, s.project_id AS space_project_id, CAST(t.untrusted OR COALESCE(o.untrusted, 0) AS BOOLEAN) AS untrusted
FROM threads t LEFT JOIN orbs o ON o.id = t.orb_id LEFT JOIN spaces s ON s.thread_id = t.id WHERE t.id = @id;
