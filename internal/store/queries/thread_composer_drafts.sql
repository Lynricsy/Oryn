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

-- One copy per device: a newer rejected save from the same device replaces it (with a new id).
-- name: UpsertThreadComposerConflict :exec
INSERT INTO thread_composer_conflicts (thread_id, id, device, text, state, base_rev, created_at)
VALUES (@thread_id, @id, @device, @text, @state, @base_rev, @created_at)
ON CONFLICT (thread_id, device) DO UPDATE SET
    id = excluded.id,
    text = excluded.text,
    state = excluded.state,
    base_rev = excluded.base_rev,
    created_at = excluded.created_at;

-- name: DeleteThreadComposerConflict :execrows
DELETE FROM thread_composer_conflicts WHERE thread_id = @thread_id AND id = @id;

-- Copies identical to the new main draft are resolved by it.
-- name: DeleteThreadComposerConflictsMatching :exec
DELETE FROM thread_composer_conflicts WHERE thread_id = @thread_id AND text = @text AND state = @state;

-- Keep the newest copies only. Withdrawn messages (device recalled-*) exist nowhere else: they stay until the owner decides.
-- name: TrimThreadComposerConflicts :exec
DELETE FROM thread_composer_conflicts
WHERE thread_composer_conflicts.thread_id = @thread_id AND thread_composer_conflicts.device NOT LIKE 'recalled-%' AND thread_composer_conflicts.id NOT IN (
    SELECT c.id FROM thread_composer_conflicts AS c WHERE c.thread_id = @thread_id AND c.device NOT LIKE 'recalled-%'
    ORDER BY c.created_at DESC, c.id DESC LIMIT @keep
);
