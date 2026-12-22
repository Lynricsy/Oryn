-- Active marks that concern one composer (thread id or 'home'): its own, plus those on files it can use that were
-- recorded elsewhere (attachments uploaded on the home page, shared library files).
-- name: ListWithheldMarks :many
SELECT DISTINCT w.ref, w.mark FROM withheld_attachments AS w
WHERE w.released = 0
  AND (w.scope = CAST(@scope AS TEXT)
    OR w.ref IN (SELECT a.id FROM attachments AS a WHERE a.thread_id = CAST(@scope AS TEXT))
    OR w.ref IN (SELECT f.id FROM assistant_files AS f WHERE f.thread_id = CAST(@scope AS TEXT) OR f.scope = 'shared'))
ORDER BY w.ref, w.mark;

-- name: GetWithheldRev :one
SELECT CAST(COALESCE(MAX(rev), 0) AS INTEGER) AS rev FROM withheld_attachments;

-- Records a mark; a mark that was already recorded (active or released) is left untouched.
-- name: AddWithheldMark :execrows
INSERT INTO withheld_attachments (scope, thread_id, ref, mark, released, rev, created_at, updated_at)
VALUES (@scope, @thread_id, @ref, @mark, 0, @rev, @now, @now)
ON CONFLICT (scope, ref, mark) DO NOTHING;

-- Releases a mark. File ids are released wherever the mark was recorded, draft item keys only in their own composer.
-- name: ReleaseWithheldMark :execrows
UPDATE withheld_attachments SET released = 1, rev = @rev, updated_at = @now
WHERE ref = @ref AND mark = @mark AND released = 0
  AND (scope = @scope OR ref GLOB 'att_*' OR ref GLOB 'afl_*');

-- Leaves a tombstone for a released mark that has not arrived yet.
-- name: AddWithheldTombstone :exec
INSERT INTO withheld_attachments (scope, thread_id, ref, mark, released, rev, created_at, updated_at)
VALUES (@scope, @thread_id, @ref, @mark, 1, @rev, @now, @now)
ON CONFLICT (scope, ref, mark) DO NOTHING;

-- Which of these attachment / library file ids must not reach an agent (recorded by any composer).
-- name: ListWithheldAmong :many
SELECT DISTINCT ref FROM withheld_attachments WHERE released = 0 AND ref IN (sqlc.slice('refs')) ORDER BY ref;

-- Library files that must not reach an agent.
-- name: ListWithheldLibraryFiles :many
SELECT DISTINCT ref FROM withheld_attachments WHERE released = 0 AND ref GLOB 'afl_*';

-- Home composer marks whose attachment no longer exists (thread marks go with their thread).
-- name: DeleteStaleHomeWithheldMarks :execrows
DELETE FROM withheld_attachments
WHERE scope = 'home' AND updated_at < @before
  AND NOT EXISTS (SELECT 1 FROM attachments a WHERE a.id = ref)
  AND NOT EXISTS (SELECT 1 FROM assistant_files f WHERE f.id = ref);
