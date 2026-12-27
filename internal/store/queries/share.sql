-- M5: public thread shares, scope reads over entries, published attachments.

-- name: InsertThreadShare :exec
INSERT INTO thread_shares (id, thread_id, slug, mode, until_seq, leaf_entry_id, title, findings, created_at, protected_from)
VALUES (@id, @thread_id, @slug, @mode, @until_seq, @leaf_entry_id, @title, @findings, @created_at, @created_at);

-- Frozen public scope of a snapshot share (branch order + SHA-256 of the raw payload at creation).
-- name: InsertThreadShareEntry :exec
INSERT INTO thread_share_entries (share_id, pos, seq, payload_sha256)
VALUES (@share_id, @pos, @seq, @payload_sha256);

-- name: ListThreadShareEntries :many
SELECT seq, payload_sha256 FROM thread_share_entries WHERE share_id = @share_id ORDER BY pos;

-- name: GetThreadShare :one
SELECT * FROM thread_shares WHERE id = @id;

-- name: GetActiveThreadShareBySlug :one
SELECT * FROM thread_shares WHERE slug = @slug AND revoked_at IS NULL;

-- name: ListActiveThreadShares :many
SELECT * FROM thread_shares WHERE revoked_at IS NULL ORDER BY created_at DESC, id DESC;

-- name: ListActiveThreadSharesByThread :many
SELECT * FROM thread_shares WHERE thread_id = @thread_id AND revoked_at IS NULL ORDER BY created_at DESC, id DESC;

-- name: RevokeThreadShare :execrows
UPDATE thread_shares SET revoked_at = CAST(@now AS INTEGER) WHERE id = @id AND revoked_at IS NULL;

-- name: CountActiveThreadShares :one
SELECT COUNT(*) FROM thread_shares WHERE thread_id = @thread_id AND revoked_at IS NULL;

-- name: ListActiveThreadShareCounts :many
SELECT thread_id, COUNT(*) AS n FROM thread_shares WHERE revoked_at IS NULL GROUP BY thread_id ORDER BY thread_id;

-- Parent links of main-session entries (file without '/') up to until_seq; input of transcript.ActiveBranch.
-- name: ListMainEntryLinks :many
SELECT seq, file, entry_id, parent_id, type FROM entries
WHERE thread_id = @thread_id AND seq <= @until_seq AND instr(file, '/') = 0
ORDER BY seq;

-- activeLeafId metadata of each main-session file's last non-synthetic entry (seq <= until_seq); payloads stay in SQLite.
-- leaf_kind: empty = no activeLeafId (entry is on the branch), "text" = points at leaf_id, anything else (null, non-string) = points nowhere.
-- Payloads without the key skip JSON parsing; invalid JSON counts as no key.
-- name: ListMainFileTailLeaves :many
SELECT e.seq,
  CAST(CASE
    WHEN instr(e.payload, CAST('"activeLeafId"' AS BLOB)) = 0 THEN ''
    WHEN NOT json_valid(CAST(e.payload AS TEXT)) THEN ''
    ELSE COALESCE(json_type(CAST(e.payload AS TEXT), '$.activeLeafId'), '')
  END AS TEXT) AS leaf_kind,
  CAST(CASE
    WHEN instr(e.payload, CAST('"activeLeafId"' AS BLOB)) = 0 THEN ''
    WHEN NOT json_valid(CAST(e.payload AS TEXT)) THEN ''
    WHEN json_type(CAST(e.payload AS TEXT), '$.activeLeafId') = 'text' THEN json_extract(CAST(e.payload AS TEXT), '$.activeLeafId')
    ELSE ''
  END AS TEXT) AS leaf_id
-- Keep the per-file aggregate outside the PK lookup. Reversing the loops can re-scan the entire thread for each entry.
FROM (
  SELECT MAX(i.seq) AS seq FROM entries AS i
  WHERE i.thread_id = @thread_id AND i.seq <= @until_seq AND instr(i.file, '/') = 0 AND substr(i.entry_id, 1, 2) <> '__'
  GROUP BY i.file
) AS t
CROSS JOIN entries AS e ON e.thread_id = @thread_id AND e.seq = t.seq
ORDER BY e.seq;

-- Main-session entries with after_seq < seq <= until_seq.
-- name: ListEntriesBySeqRange :many
SELECT * FROM entries
WHERE thread_id = @thread_id AND seq > @after_seq AND seq <= @until_seq AND instr(file, '/') = 0
ORDER BY seq
LIMIT @limit;

-- Main-session entry sizes for the given seqs, without reading payloads (length() of a BLOB comes from the record header).
-- Byte admission for public pages runs on these before any payload is loaded.
-- name: ListEntrySizesBySeqs :many
SELECT seq, CAST(length(payload) AS INTEGER) AS size FROM entries
WHERE thread_id = @thread_id AND instr(file, '/') = 0 AND seq IN (sqlc.slice('seqs'))
ORDER BY seq;

-- Main-session entries for exactly the given seqs.
-- name: ListEntriesBySeqs :many
SELECT * FROM entries
WHERE thread_id = @thread_id AND instr(file, '/') = 0 AND seq IN (sqlc.slice('seqs'))
ORDER BY seq;

-- What these custom / custom_message entries are, without loading their payloads: the owner's own input (a skill) or not,
-- and whether it was put into the running turn.
-- name: ListEntryCustoms :many
SELECT seq, CAST(COALESCE(json_extract(body, '$.customType'), '') AS TEXT) AS custom_type,
    CAST(COALESCE(json_extract(body, '$.attribution') = 'user', 0) AS INTEGER) AS from_user,
    CAST(COALESCE(json_extract(body, '$.details.steering'), 0) AS INTEGER) AS steering
FROM (SELECT seq, CASE WHEN json_valid(CAST(payload AS TEXT)) THEN CAST(payload AS TEXT) ELSE '{}' END AS body
    FROM entries WHERE thread_id = @thread_id AND seq IN (sqlc.slice('seqs')));

-- Main-session entries (seq <= until_seq) whose raw payload contains needle (e.g. "blob:sha256:<hex>").
-- name: ListEntrySeqsContaining :many
SELECT seq FROM entries
WHERE thread_id = @thread_id AND seq <= @until_seq AND instr(file, '/') = 0
  AND instr(payload, CAST(@needle AS BLOB)) > 0
ORDER BY seq;

-- Main-session model_change entries and Oryn model-source records up to until_seq (payload included).
-- Explicit type IN ('model_change', 'custom') matches partial index entries_main_model.
-- name: ListModelSourceEntries :many
SELECT seq, file, entry_id, parent_id, type, payload FROM entries
WHERE thread_id = @thread_id AND seq <= @until_seq AND instr(file, '/') = 0
  AND type IN ('model_change', 'custom')
  AND (type = 'model_change' OR instr(payload, CAST('oryn-model-source' AS BLOB)) > 0)
ORDER BY seq;

-- Main-session messages up to until_seq that send a check's findings back (payload included; caller parses).
-- name: ListCheckBackEntries :many
SELECT seq, payload FROM entries
WHERE thread_id = @thread_id AND seq <= @until_seq AND instr(file, '/') = 0
  AND type = 'message' AND instr(payload, CAST('[Oryn check ' AS BLOB)) > 0
ORDER BY seq;

-- Main-session message entries up to until_seq that may contain a `task` tool call (payload included; caller parses).
-- name: ListTaskCallEntries :many
SELECT seq, type, payload FROM entries
WHERE thread_id = @thread_id AND seq <= @until_seq AND instr(file, '/') = 0
  AND type = 'message' AND instr(payload, CAST('"name":"task"' AS BLOB)) > 0
ORDER BY seq;

-- Candidate advisor messages (substring match on the raw payload); the caller decides on the public view.
-- name: ListAdvisorEntries :many
SELECT * FROM entries
WHERE thread_id = @thread_id AND seq <= @until_seq AND instr(file, '/') = 0
  AND type = 'custom_message' AND instr(payload, CAST('"customType":"advisor"' AS BLOB)) > 0
ORDER BY seq;

-- Identity frozen when a snapshot share is created (PublicShareIdentity JSON); live shares have no row.
-- name: InsertThreadShareIdentity :exec
INSERT INTO thread_share_identities (share_id, payload) VALUES (@share_id, @payload);

-- Clean up snapshot entry digest rows when revoking a share (ST1-07).
-- name: DeleteThreadShareEntries :exec
DELETE FROM thread_share_entries WHERE share_id = @share_id;

-- name: GetThreadShareIdentity :one
SELECT payload FROM thread_share_identities WHERE share_id = @share_id;

-- name: DeleteThreadShareIdentity :exec
DELETE FROM thread_share_identities WHERE share_id = @share_id;

-- name: InsertPublishedFile :exec
INSERT INTO published_files (id, attachment_id, slug, created_at)
VALUES (@id, @attachment_id, @slug, @created_at);

-- name: GetActivePublishedFileBySlug :one
SELECT sqlc.embed(p), sqlc.embed(a)
FROM published_files p JOIN attachments a ON a.id = p.attachment_id
WHERE p.slug = @slug AND p.revoked_at IS NULL;

-- name: GetActivePublishedFileByAttachment :one
SELECT * FROM published_files WHERE attachment_id = @attachment_id AND revoked_at IS NULL;

-- name: ListActivePublishedFiles :many
SELECT sqlc.embed(p), sqlc.embed(a)
FROM published_files p JOIN attachments a ON a.id = p.attachment_id
WHERE p.revoked_at IS NULL
ORDER BY p.created_at DESC, p.id DESC;

-- name: ListActivePublishedFilesByThread :many
SELECT sqlc.embed(p), sqlc.embed(a)
FROM published_files p JOIN attachments a ON a.id = p.attachment_id
WHERE a.thread_id = CAST(@thread_id AS TEXT) AND p.revoked_at IS NULL
ORDER BY p.created_at DESC, p.id DESC;

-- Active publications for a set of attachments (publicUrl on attachment lists).
-- name: ListActivePublishedFilesByAttachments :many
SELECT * FROM published_files
WHERE attachment_id IN (sqlc.slice('attachment_ids')) AND revoked_at IS NULL;

-- name: RevokePublishedFile :execrows
UPDATE published_files SET revoked_at = CAST(@now AS INTEGER) WHERE id = @id AND revoked_at IS NULL;
