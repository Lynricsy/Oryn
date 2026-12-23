-- Entries and replication cursors (plan section D, entry ingestion rules).

-- Upsert by (thread_id, file, entry_id): new rows take threads.last_seq + 1 (trigger then bumps last_seq);
-- existing rows keep their seq and clear stale. Returns the row's seq.
-- name: UpsertEntry :one
INSERT INTO entries (thread_id, seq, file, entry_id, parent_id, type, ts, payload, stale)
VALUES (@thread_id, (SELECT t.last_seq + 1 FROM threads t WHERE t.id = @thread_id),
        @file, @entry_id, @parent_id, @type, @ts, @payload, 0)
ON CONFLICT (thread_id, file, entry_id) DO UPDATE SET
    parent_id = excluded.parent_id,
    type      = excluded.type,
    ts        = excluded.ts,
    payload   = excluded.payload,
    stale     = 0
RETURNING seq;

-- entries.reset: mark the file's existing rows stale.
-- name: MarkEntriesStale :execrows
UPDATE entries SET stale = 1 WHERE thread_id = @thread_id AND file = @file;

-- entries.reset_done: delete rows still stale.
-- name: DeleteStaleEntries :execrows
DELETE FROM entries WHERE thread_id = @thread_id AND file = @file AND stale = 1;

-- name: GetThreadEntryCursor :one
SELECT last_seq, leaf_entry_id FROM threads WHERE id = @id;

-- name: ListEntriesRange :many
SELECT seq, file, entry_id, parent_id, type, ts, payload FROM entries
WHERE thread_id = @thread_id AND seq > @after_seq AND seq <= @up_to ORDER BY seq LIMIT @limit;

-- name: ListEntriesAfter :many
SELECT * FROM entries WHERE thread_id = @thread_id AND seq > @after_seq ORDER BY seq LIMIT @limit;

-- Probe the extra row on the covering (thread_id, seq) index in the same snapshot.
-- The uncorrelated EXISTS runs once; the next payload may be very large.
-- name: ListEntryPageAfter :many
SELECT seq, file, entry_id, parent_id, type, ts, payload,
       EXISTS(SELECT 1 FROM entries p WHERE p.thread_id = @thread_id AND p.seq > @after_seq LIMIT 1 OFFSET @limit) AS has_more
FROM entries e WHERE e.thread_id = @thread_id AND e.seq > @after_seq ORDER BY e.seq LIMIT @limit;

-- Earlier page (M19): rows before before_seq, newest first; the service reverses them.
-- name: ListEntriesBefore :many
SELECT seq, file, entry_id, parent_id, type, ts, payload,
       EXISTS(SELECT 1 FROM entries p WHERE p.thread_id = @thread_id AND p.seq < @before_seq LIMIT 1 OFFSET @limit) AS has_more
FROM entries e WHERE e.thread_id = @thread_id AND e.seq < @before_seq ORDER BY e.seq DESC LIMIT @limit;

-- Tail window start (M19): the smallest seq among the newest n rows minus one; 0 when the thread has fewer than n rows.
-- name: GetTailStartSeq :one
SELECT CAST(CASE WHEN CAST(@n AS INTEGER) > 0 THEN
    COALESCE((SELECT e.seq - 1 FROM entries e WHERE e.thread_id = @thread_id
              ORDER BY e.seq DESC LIMIT 1 OFFSET (CAST(@n AS INTEGER) - 1)), 0)
    ELSE (SELECT MIN(t.seq) - 1 FROM entries t WHERE t.thread_id = @thread_id AND CAST(@n AS INTEGER) < 0)
END AS INTEGER) AS start_seq;

-- name: GetEntry :one
SELECT * FROM entries WHERE thread_id = @thread_id AND file = @file AND entry_id = @entry_id;

-- name: UpsertEntryCursor :exec
INSERT INTO entry_cursors (thread_id, file, byte_offset) VALUES (@thread_id, @file, @byte_offset)
ON CONFLICT (thread_id, file) DO UPDATE SET byte_offset = excluded.byte_offset;

-- name: GetEntryCursor :one
SELECT * FROM entry_cursors WHERE thread_id = @thread_id AND file = @file;

-- name: ListEntryCursors :many
SELECT * FROM entry_cursors WHERE thread_id = @thread_id ORDER BY file;

-- name: DeleteEntryCursor :exec
DELETE FROM entry_cursors WHERE thread_id = @thread_id AND file = @file;

-- Entries of a thread that carry an image, by its blob reference (blob_refs answers "none" without reading any payload).
-- name: ListEntriesWithBlob :many
SELECT e.payload FROM entries AS e
WHERE e.thread_id = @thread_id
  AND EXISTS (SELECT 1 FROM blob_refs AS r WHERE r.sha256 = CAST(@sha256 AS TEXT) AND r.thread_id = @thread_id)
  AND instr(CAST(e.payload AS BLOB), CAST('blob:sha256:' || CAST(@sha256 AS TEXT) AS BLOB)) > 0
ORDER BY e.seq;
