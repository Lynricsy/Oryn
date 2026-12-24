-- Composer draft sync (thread_composer_drafts / thread_composer_conflicts, see 0137). Comments stay ASCII: sqlc mis-parses multibyte text here.

-- name: GetThreadComposerDraft :one
SELECT * FROM thread_composer_drafts WHERE thread_id = @thread_id;

-- name: UpsertThreadComposerDraft :exec
INSERT INTO thread_composer_drafts (thread_id, rev, text, state, device, updated_at, sent_rev, sent_device, cleared_rev)
VALUES (@thread_id, @rev, @text, @state, @device, @updated_at, @sent_rev, @sent_device, @cleared_rev)
ON CONFLICT (thread_id) DO UPDATE SET
    rev = excluded.rev,
    text = excluded.text,
    state = excluded.state,
    device = excluded.device,
    updated_at = excluded.updated_at,
    sent_rev = excluded.sent_rev,
    sent_device = excluded.sent_device,
    cleared_rev = excluded.cleared_rev;

-- name: ListThreadComposerConflicts :many
SELECT * FROM thread_composer_conflicts WHERE thread_id = @thread_id ORDER BY created_at, id;

-- name: InsertThreadComposerConflict :exec
INSERT INTO thread_composer_conflicts (thread_id, id, device, text, state, base_rev, created_at)
VALUES (@thread_id, @id, @device, @text, @state, @base_rev, @created_at);

-- What a rejected save supersedes: the copy it names (the same text, typed on) and an identical one from the same device.
-- name: DeleteSupersededThreadComposerConflict :exec
DELETE FROM thread_composer_conflicts WHERE thread_id = @thread_id AND device = @device AND (id = @replaces OR (text = @text AND state = @state));

-- name: DeleteThreadComposerConflict :execrows
DELETE FROM thread_composer_conflicts WHERE thread_id = @thread_id AND id = @id;

-- Copies identical to the new main draft are resolved by it, except messages the owner did not write (ComposerConflict.Auto): the agent
-- never got them, and clearing the draft would lose them.
-- name: DeleteThreadComposerConflictsMatching :exec
DELETE FROM thread_composer_conflicts WHERE thread_id = @thread_id AND text = @text AND state = @state
  AND device NOT LIKE 'unsent-%-auto' AND device NOT LIKE 'recalled-%-main-auto';

-- Keep the newest copies only. Withdrawn and undelivered messages (device recalled-*, unsent-*) exist nowhere else: they stay until the owner decides.
-- name: TrimThreadComposerConflicts :exec
DELETE FROM thread_composer_conflicts
WHERE thread_composer_conflicts.thread_id = @thread_id AND thread_composer_conflicts.device NOT LIKE 'recalled-%' AND thread_composer_conflicts.device NOT LIKE 'unsent-%' AND thread_composer_conflicts.id NOT IN (
    SELECT c.id FROM thread_composer_conflicts AS c WHERE c.thread_id = @thread_id AND c.device NOT LIKE 'recalled-%' AND c.device NOT LIKE 'unsent-%'
    ORDER BY c.created_at DESC, c.id DESC LIMIT @keep
);
