-- M51 oryn:// references: chat secret metadata a thread may reference (never the ciphertext). Same visibility as
-- registration (ListChatSecretCandidates / ListThreadChatSecrets): the thread's own thread-scoped secrets, its project's,
-- and global ones; an untrusted thread (threads.untrusted or its orb's orbs.untrusted) gets only the thread-scoped secrets
-- pasted in it. Unlike registration, unbound thread-scoped secrets are left out: until a message binds one it belongs
-- to no thread. The caller picks thread > project > global per id.

-- name: ListThreadRefSecrets :many
SELECT c.id, c.scope, c.label FROM chat_secrets c
WHERE ((c.scope = 'thread' AND c.thread_id = @thread_id)
    OR (c.scope = 'project' AND c.project_id = (SELECT COALESCE(t.project_id, s.project_id) FROM threads t LEFT JOIN spaces s ON s.thread_id = t.id WHERE t.id = @thread_id))
    OR c.scope = 'global')
  AND ((c.scope = 'thread' AND c.pasted)
    OR NOT (SELECT t.untrusted OR COALESCE(o.untrusted, 0) FROM threads t LEFT JOIN orbs o ON o.id = t.orb_id WHERE t.id = @thread_id))
  AND c.id = COALESCE(sqlc.narg(id), c.id)
ORDER BY c.updated_at DESC, c.scope, c.id;
