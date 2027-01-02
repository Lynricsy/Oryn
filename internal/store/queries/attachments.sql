-- name: InsertAttachment :exec
INSERT INTO attachments (id, thread_id, name, mime, size, sha256, created_at)
VALUES (@id, @thread_id, @name, @mime, @size, @sha256, @created_at);

-- name: GetAttachment :one
SELECT id, thread_id, name, mime, size, sha256, created_at FROM attachments WHERE id = @id;

-- name: ListAttachmentsByThread :many
SELECT id, thread_id, name, mime, size, sha256, created_at FROM attachments WHERE thread_id = @thread_id ORDER BY created_at, id;

-- Binds to a thread: 1 row when unbound, already bound to the same thread, or inherited by it from the thread it was forked from
-- (the owner stays), else 0.
-- name: BindAttachment :execrows
UPDATE attachments SET thread_id = COALESCE(thread_id, @thread_id)
WHERE id = @id AND (thread_id IS NULL OR thread_id = @thread_id
    OR EXISTS (SELECT 1 FROM attachment_grants AS g WHERE g.attachment_id = attachments.id AND g.thread_id = @thread_id));

-- Attachments a thread can use: its own and those inherited by a fork.
-- name: ListUsableAttachments :many
SELECT a.id, a.thread_id, a.name, a.mime, a.size, a.sha256, a.created_at FROM attachments AS a
WHERE a.thread_id = CAST(@thread_id AS TEXT)
   OR a.id IN (SELECT g.attachment_id FROM attachment_grants AS g WHERE g.thread_id = CAST(@thread_id AS TEXT))
ORDER BY a.created_at, a.id;

-- name: GrantAttachment :exec
INSERT INTO attachment_grants (thread_id, attachment_id) VALUES (@thread_id, @attachment_id) ON CONFLICT DO NOTHING;

-- Attachments other threads delivered to an orb that a fork copied from it may not use: their files are in the copied environment.
-- name: ListUngrantedOnOrb :many
SELECT t.id AS thread_id, a.id FROM threads AS t
JOIN attachments AS a ON a.thread_id = t.id OR a.id IN (SELECT g.attachment_id FROM attachment_grants AS g WHERE g.thread_id = t.id)
WHERE (t.orb_id = CAST(@orb_id AS TEXT) OR t.id = CAST(@source_id AS TEXT)) AND t.id <> CAST(@fork_id AS TEXT)
  AND a.id NOT IN (SELECT o.attachment_id FROM attachment_grants AS o WHERE o.thread_id = CAST(@fork_id AS TEXT))
ORDER BY t.id, a.id;

-- name: HasAttachmentGrant :one
SELECT EXISTS (SELECT 1 FROM attachment_grants WHERE thread_id = @thread_id AND attachment_id = @attachment_id);

-- Threads that inherited an attachment.
-- name: ListAttachmentGrantees :many
SELECT thread_id FROM attachment_grants WHERE attachment_id = @attachment_id ORDER BY thread_id;

-- Attachments of a thread that its forks (archived ones too) still use: they lose them when it goes.
-- name: ListAttachmentsInForks :many
SELECT DISTINCT a.id FROM attachments AS a JOIN attachment_grants AS g ON g.attachment_id = a.id
WHERE a.thread_id = CAST(@thread_id AS TEXT);

-- name: DeleteAttachment :execrows
DELETE FROM attachments WHERE id = @id;

-- Attachments created before @ts that are still unbound (for cleanup). A message waiting to be delivered still needs its attachments.
-- name: ListUnboundAttachmentsBefore :many
SELECT a.id, a.thread_id, a.name, a.mime, a.size, a.sha256, a.created_at FROM attachments AS a WHERE a.thread_id IS NULL AND a.created_at < @ts
    AND NOT EXISTS (SELECT 1 FROM thread_sends AS s, json_each(s.attachments) AS j WHERE s.frame IS NOT NULL AND j.value = a.id)
ORDER BY a.created_at, a.id;

-- Attachments of a thread with exactly these bytes.
-- name: ListThreadAttachmentsBySum :many
SELECT a.id FROM attachments AS a
WHERE a.sha256 = @sha256 AND (a.thread_id = CAST(@thread_id AS TEXT)
   OR a.id IN (SELECT g.attachment_id FROM attachment_grants AS g WHERE g.thread_id = CAST(@thread_id AS TEXT)))
ORDER BY a.id;
