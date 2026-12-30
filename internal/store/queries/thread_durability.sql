-- Thread durability: startup input, fork continuations, transcript revision (migration 0006).

-- name: ListArchivedStartupThreads :many
SELECT id FROM threads WHERE archived_at IS NOT NULL AND kind = 'work' AND length(startup_frames) > 0;

-- name: SetThreadStartupFrames :exec
UPDATE threads SET startup_frames = @startup_frames WHERE id = @id;

-- Held input (orb swap, M39 restore): frames plus the main-session message count when holding began; a held
-- prompt only counts as delivered once the count exceeds startup_after (migration 0091).
-- name: SetThreadStartupHold :exec
UPDATE threads SET startup_frames = @startup_frames, startup_after = @startup_after WHERE id = @id;

-- name: SetThreadForkOp :exec
UPDATE threads SET fork_op = @fork_op WHERE id = @id;

-- Binds the thread to its orb and advances the fork stage in one statement. 0 rows = the thread was deleted
-- meanwhile and the caller owns (and must reclaim) the orb.
-- name: SetThreadOrbAndForkOp :execrows
UPDATE threads SET orb_id = @orb_id, fork_op = @fork_op, updated_at = @updated_at WHERE id = @id;

-- name: ListThreadsWithForkOp :many
SELECT * FROM threads WHERE length(fork_op) > 0 ORDER BY created_at;

-- name: BumpTranscriptRev :one
UPDATE threads SET transcript_rev = transcript_rev + 1 WHERE id = @id RETURNING transcript_rev;

-- name: CountThreadMessageEntries :one
SELECT COUNT(*) FROM entries WHERE thread_id = @thread_id AND type = 'message' AND instr(file, '/') = 0;

-- name: EntryIDExists :one
SELECT COUNT(*) FROM entries WHERE thread_id = @thread_id AND entry_id = @entry_id AND instr(file, '/') = 0;

-- Newest non-synthetic main-file entry (leaf fallback after a rewrite removed the leaf).
-- name: LastMainEntryID :one
SELECT entry_id FROM entries
WHERE thread_id = @thread_id AND instr(file, '/') = 0 AND substr(entry_id, 1, 2) <> '__'
ORDER BY seq DESC LIMIT 1;

-- Orb state together with the id of its latest orb_events row (orbs.Event.Seq), read atomically. maintenance is the
-- latest event's detail.maintenance (a failure during a reclaim's maintenance wake); only meaningful when failed.
-- name: GetOrbStateSeq :one
SELECT o.state, CAST(COALESCE((SELECT MAX(e.id) FROM orb_events e WHERE e.orb_id = o.id), 0) AS INTEGER) AS seq,
    CAST(COALESCE((SELECT json_extract(e.detail, '$.maintenance') FROM orb_events e WHERE e.orb_id = o.id
                   ORDER BY e.id DESC LIMIT 1), 0) AS INTEGER) AS maintenance
FROM orbs o WHERE o.id = @id;

-- detail.maintenance of one orb_events row (a state event's Seq); no row reads as 0.
-- name: GetOrbEventMaintenance :one
SELECT CAST(COALESCE((SELECT json_extract(detail, '$.maintenance') FROM orb_events WHERE id = @id), 0) AS INTEGER);

-- A snapshot-spawned orb not yet bound to any thread (fork copy recovery: reuse instead of creating another).
-- Created with snapshot_of = image = the snapshot id (orbs.insertOrb), so look it up by that id.
-- name: FindUnboundSnapshotOrb :one
SELECT * FROM orbs o
WHERE o.snapshot_of = CAST(@snapshot_id AS TEXT) AND o.image = CAST(@snapshot_id AS TEXT) AND o.deleted_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM threads t WHERE t.orb_id = o.id)
ORDER BY o.created_at LIMIT 1;
