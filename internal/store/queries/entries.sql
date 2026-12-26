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

-- Drop one row so that its re-sent content takes a new seq (rewritten files keep file order).
-- name: DeleteEntryAt :exec
DELETE FROM entries WHERE thread_id = @thread_id AND seq = @seq;

-- Rows of one file, not counting the title slot (omp rewrites it in place without re-sending it).
-- name: CountFileEntries :one
SELECT count(*) FROM entries WHERE thread_id = @thread_id AND file = @file AND entry_id <> '__title__';

-- entries.reset_done: delete rows still stale.
-- name: DeleteStaleEntries :execrows
DELETE FROM entries WHERE thread_id = @thread_id AND file = @file AND stale = 1;

-- Whether the conversation went on at or after @since (unix ms): omp's own bookkeeping entries do not count.
-- name: HasMessagesSince :one
SELECT EXISTS (SELECT 1 FROM entries WHERE thread_id = @thread_id AND type IN ('message', 'custom_message') AND ts >= CAST(@since AS INTEGER));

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
INSERT INTO entry_cursors (thread_id, file, byte_offset, digest) VALUES (@thread_id, @file, @byte_offset, @digest)
ON CONFLICT (thread_id, file) DO UPDATE SET byte_offset = excluded.byte_offset, digest = excluded.digest;

-- entries.reset: replicate the file again from the start; state 2 until entries.reset_done commits.
-- name: RestartEntryCursor :exec
INSERT INTO entry_cursors (thread_id, file, byte_offset, state) VALUES (@thread_id, @file, 0, 2)
ON CONFLICT (thread_id, file) DO UPDATE SET byte_offset = 0, state = 2, digest = '';

-- The stored rows match the file up to byte_offset (state 1 -> 0); digest covers that prefix.
-- name: VerifyEntryCursor :exec
UPDATE entry_cursors SET state = 0, digest = @digest WHERE thread_id = @thread_id AND file = @file;

-- name: SettleEntryCursor :exec
UPDATE entry_cursors SET state = 0 WHERE thread_id = @thread_id AND file = @file;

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

-- Messages with an attachment block that a fork at an entry inherits: those on the path from it back to the start of its branch, or
-- everything in its session file when the whole session is copied.
-- name: ListForkAttachmentMessages :many
WITH RECURSIVE branch (file, entry_id, parent_id) AS (
    SELECT e.file, e.entry_id, e.parent_id FROM entries AS e
    WHERE e.thread_id = CAST(@thread_id AS TEXT) AND e.entry_id = CAST(@entry_id AS TEXT)
    UNION
    SELECT p.file, p.entry_id, p.parent_id FROM branch AS b
    JOIN entries AS p ON p.thread_id = CAST(@thread_id AS TEXT) AND p.file = b.file AND p.entry_id = b.parent_id
)
SELECT m.payload FROM entries AS m
WHERE m.thread_id = CAST(@thread_id AS TEXT) AND m.type = 'message' AND m.stale = 0
  AND m.file IN (SELECT b.file FROM branch AS b)
  AND (CAST(@whole AS INTEGER) = 1 OR EXISTS (SELECT 1 FROM branch AS b WHERE b.file = m.file AND b.entry_id = m.entry_id))
  AND instr(CAST(m.payload AS TEXT), 'oryn-attachments') > 0;

-- Messages that carried writing-block edits to the agent, on any branch.
-- name: ListDraftEditMessages :many
SELECT seq, payload FROM entries
WHERE thread_id = @thread_id AND type = 'message' AND stale = 0
  AND instr(CAST(payload AS TEXT), 'oryn-draft-edits') > 0 ORDER BY seq;

-- Writing the sessions of a thread back into a new environment (threads/renew.go): one row per file with the size it has when
-- every row is written as its payload plus a newline.
-- name: ListSessionFiles :many
SELECT file, CAST(SUM(octet_length(payload) + 1) AS INTEGER) AS size FROM entries
WHERE thread_id = @thread_id GROUP BY file ORDER BY file;

-- name: ListFileEntries :many
SELECT seq, payload FROM entries
WHERE thread_id = @thread_id AND file = @file AND seq > @after_seq ORDER BY seq LIMIT @limit;

-- The file in the new environment is @byte_offset long and holds exactly the stored rows; compared once on connect (state 1).
-- name: RenewEntryCursor :exec
INSERT INTO entry_cursors (thread_id, file, byte_offset, state) VALUES (@thread_id, @file, @byte_offset, 1)
ON CONFLICT (thread_id, file) DO UPDATE SET byte_offset = excluded.byte_offset, state = 1, digest = '';

-- name: SettleThreadEntries :exec
UPDATE entries SET stale = 0 WHERE thread_id = @thread_id AND stale = 1;
