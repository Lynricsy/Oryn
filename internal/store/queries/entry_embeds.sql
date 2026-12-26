-- M51 entry snapshots of embedded local media (migration 0119).

-- First report wins: resends and reset resends never overwrite (affected rows = 0).
-- name: InsertEntryEmbed :execrows
INSERT INTO entry_embeds (thread_id, entry_id, target, sha256, size, mime, name, created_at)
VALUES (@thread_id, @entry_id, @target, @sha256, @size, @mime, @name, @created_at)
ON CONFLICT DO NOTHING;

-- Skip binding a page of message IDs when the thread has no snapshots.
-- name: HasEntryEmbeds :one
SELECT EXISTS(SELECT 1 FROM entry_embeds WHERE thread_id = @thread_id);

-- Embeds of a batch of entries of one thread (Entry.embeds on REST pages and WS pushes).
-- Bind one JSON array so every batch size uses the same prepared statement.
-- name: ListEntryEmbeds :many
SELECT entry_id, target, sha256, size, mime, name FROM entry_embeds
WHERE thread_id = @thread_id AND entry_id IN (SELECT value FROM json_each(CAST(@entry_ids AS TEXT)))
ORDER BY entry_id, target;

-- Main-session entries (seq up to until_seq) of a thread that registered a snapshot with this sha (public share blob authorization).
-- name: ListEntryEmbedSeqsBySha :many
SELECT e.seq, m.target FROM entry_embeds m
JOIN entries e ON e.thread_id = m.thread_id AND e.entry_id = m.entry_id
WHERE m.thread_id = @thread_id AND m.sha256 = @sha256 AND e.seq <= @until_seq AND instr(e.file, '/') = 0
ORDER BY e.seq;

-- A video / audio media type some entry registered for this sha (inline serving of GET blobs/{sha}).
-- name: GetEntryEmbedMediaMime :one
SELECT mime FROM entry_embeds
WHERE sha256 = @sha256 AND (mime LIKE 'video/%' OR mime LIKE 'audio/%')
ORDER BY mime LIMIT 1;
