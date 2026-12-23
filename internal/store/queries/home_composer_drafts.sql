-- name: GetHomeComposerDraft :one
SELECT * FROM home_composer_drafts WHERE thread_id = @thread_id;

-- name: UpsertHomeComposerDraft :exec
INSERT INTO home_composer_drafts (thread_id, rev, text, state, device, updated_at, sent_rev, sent_device, cleared_rev)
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

-- name: ListHomeComposerConflicts :many
SELECT * FROM home_composer_conflicts WHERE thread_id = @thread_id ORDER BY created_at, id;

-- name: InsertHomeComposerConflict :exec
INSERT INTO home_composer_conflicts (thread_id, id, device, text, state, base_rev, created_at)
VALUES (@thread_id, @id, @device, @text, @state, @base_rev, @created_at);

-- name: DeleteSupersededHomeComposerConflict :exec
DELETE FROM home_composer_conflicts WHERE thread_id = @thread_id AND device = @device AND (id = @replaces OR (text = @text AND state = @state));

-- name: DeleteHomeComposerConflict :execrows
DELETE FROM home_composer_conflicts WHERE id = @id;

-- name: DeleteHomeComposerConflictsMatching :exec
DELETE FROM home_composer_conflicts WHERE thread_id = @thread_id AND text = @text AND state = @state;

-- name: TrimHomeComposerConflicts :exec
DELETE FROM home_composer_conflicts WHERE home_composer_conflicts.id NOT IN (
    SELECT c.id FROM home_composer_conflicts AS c ORDER BY c.created_at DESC, c.id DESC LIMIT @keep
);
