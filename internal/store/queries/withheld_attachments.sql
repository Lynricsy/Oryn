-- Active marks that concern one composer (thread id or 'home'): its own, plus those on files it can use that were
-- recorded elsewhere (attachments uploaded on the home page, library files that are shared or whose conversation is gone).
-- name: ListWithheldMarks :many
SELECT DISTINCT w.ref, w.mark FROM withheld_attachments AS w
WHERE w.released = 0
  AND (w.scope = CAST(@scope AS TEXT)
    OR w.ref IN (SELECT a.id FROM attachments AS a WHERE a.thread_id = CAST(@scope AS TEXT))
    OR w.ref IN (SELECT g.attachment_id FROM attachment_grants AS g WHERE g.thread_id = CAST(@scope AS TEXT))
    OR w.ref IN (SELECT f.id FROM assistant_files AS f WHERE f.thread_id = CAST(@scope AS TEXT) OR f.thread_id IS NULL OR f.scope = 'shared'))
ORDER BY w.ref, w.mark;

-- name: GetWithheldRev :one
SELECT CAST(COALESCE(MAX(rev), 0) AS INTEGER) AS rev FROM withheld_attachments;

-- Records a mark on one version, active or as a tombstone (released, when a restored version passes its state on). A mark already
-- known for this version is left untouched, so a released one never comes back; file ids are the same version in every composer.
-- The composer's thread may be gone while a fork still uses its images: the row then goes with the fork, like the rest of them.
-- name: AddWithheldMark :execrows
INSERT INTO withheld_attachments (scope, thread_id, ref, mark, released, rev, created_at, updated_at)
SELECT CAST(@scope AS TEXT), COALESCE((SELECT t.id FROM threads AS t WHERE t.id = CAST(@scope AS TEXT)),
        (SELECT l.thread_id FROM attachment_lineage AS l WHERE l.scope = CAST(@scope AS TEXT) LIMIT 1),
        (SELECT o.thread_id FROM withheld_attachments AS o WHERE o.scope = CAST(@scope AS TEXT) LIMIT 1)), CAST(@ref AS TEXT), CAST(@mark AS TEXT), CAST(@released AS INTEGER),
    CAST(@rev AS INTEGER), CAST(@now AS INTEGER), CAST(@now AS INTEGER)
WHERE NOT EXISTS (
    SELECT 1 FROM withheld_attachments AS w
    WHERE w.ref = CAST(@ref AS TEXT) AND w.mark = CAST(@mark AS TEXT)
      AND (w.scope = CAST(@scope AS TEXT) OR w.ref GLOB 'att_*' OR w.ref GLOB 'afl_*' OR w.ref GLOB 'img_*'));

-- Releases a mark. File ids are released wherever the mark was recorded, draft item keys only in their own composer.
-- name: ReleaseWithheldMark :execrows
UPDATE withheld_attachments SET released = 1, rev = @rev, updated_at = @now
WHERE ref = @ref AND mark = @mark AND released = 0
  AND (scope = @scope OR ref GLOB 'att_*' OR ref GLOB 'afl_*' OR ref GLOB 'img_*');

-- Every mark ever recorded on a ref (keys: filter by scope), including released ones.
-- name: ListMarksOfRef :many
SELECT * FROM withheld_attachments WHERE ref = @ref;

-- Every version a mark was recorded on.
-- name: ListRefsOfMark :many
SELECT * FROM withheld_attachments WHERE mark = @mark;

-- Marks from before redactions were tied to the copy that completed them, still active.
-- name: ListLegacyMarks :many
SELECT scope, ref, mark FROM withheld_attachments WHERE legacy = 1 AND released = 0 ORDER BY scope, ref, mark;

-- Every mark recorded by one composer.
-- name: ListMarksOfScope :many
SELECT scope, ref, mark, released, withdrawn, rev FROM withheld_attachments WHERE scope = @scope ORDER BY ref, mark;

-- A redaction that was not completed: its mark is void on every version it reached.
-- name: WithdrawWithheldMark :many
UPDATE withheld_attachments SET released = 1, withdrawn = 1, rev = @rev, updated_at = @now
WHERE mark = @mark AND withdrawn = 0
RETURNING scope, ref;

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

-- name: AddLineage :execrows
INSERT INTO attachment_lineage (scope, thread_id, child, parent, kind, name, created_at, uploaded)
VALUES (@scope, @thread_id, @child, @parent, @kind, @name, @now, @uploaded)
ON CONFLICT DO NOTHING;

-- Every recorded relation of a ref (keys: filter by scope).
-- name: ListLineageOfRef :many
SELECT * FROM attachment_lineage AS l WHERE l.child = @ref OR l.parent = @ref;

-- Every edge between images, to find families nothing uses any more.
-- name: ListLineageLinks :many
SELECT scope, child, parent, kind, thread_id, created_at FROM attachment_lineage;

-- name: ListMarkedRefs :many
SELECT DISTINCT scope, ref, thread_id FROM withheld_attachments;

-- Images with a record whose file still exists.
-- name: ListRecordedFiles :many
SELECT r.ref FROM (SELECT w.ref FROM withheld_attachments AS w UNION SELECT l.child FROM attachment_lineage AS l UNION SELECT p.parent FROM attachment_lineage AS p) AS r
WHERE EXISTS (SELECT 1 FROM attachments AS a WHERE a.id = r.ref) OR EXISTS (SELECT 1 FROM assistant_files AS f WHERE f.id = r.ref);

-- name: DeleteOrphanMarks :exec
DELETE FROM withheld_attachments WHERE scope = @scope AND ref = @ref AND thread_id IS NULL;

-- name: DeleteOrphanLineage :exec
DELETE FROM attachment_lineage WHERE scope = @scope AND child = @child AND thread_id IS NULL;

-- What a file the control plane just stored was copied from: the same bytes among what its source thread can use, else a library file its
-- conversation can see, else any library file (they are also copied into workspaces, put_thread_file). The same picture may have been
-- uploaded more than once: a withheld one first, then the newest.
-- name: FindCopySource :many
SELECT c.id FROM (
    SELECT a.id, a.created_at, 0 AS far FROM attachments AS a
    WHERE a.sha256 = CAST(@sha256 AS TEXT) AND (a.thread_id = CAST(@source_thread_id AS TEXT)
        OR a.id IN (SELECT g.attachment_id FROM attachment_grants AS g WHERE g.thread_id = CAST(@source_thread_id AS TEXT)))
    UNION ALL
    SELECT f.id, f.created_at, CASE WHEN f.scope = 'shared' OR f.thread_id = CAST(@thread_id AS TEXT) THEN 1 ELSE 2 END
    FROM assistant_files AS f WHERE f.sha256 = CAST(@sha256 AS TEXT)) AS c
WHERE c.id <> CAST(@id AS TEXT)
ORDER BY c.far, EXISTS (SELECT 1 FROM withheld_attachments AS w WHERE w.ref = c.id AND w.released = 0) DESC, c.created_at DESC, c.id DESC
LIMIT 1;

-- Unredacted copies that could not be deleted from the environment yet.
-- name: AddOrbWithheldCopy :exec
INSERT INTO orb_withheld_copies (thread_id, orb_id, ref, created_at) VALUES (@thread_id, @orb_id, @ref, @created_at) ON CONFLICT DO NOTHING;

-- name: ListOrbWithheldCopies :many
SELECT c.orb_id, c.ref, c.created_at, CAST(COALESCE(a.name, '') AS TEXT) AS name,
    CAST(EXISTS (SELECT 1 FROM withheld_attachments AS w WHERE w.ref = c.ref AND w.released = 0) AS INTEGER) AS withheld
FROM orb_withheld_copies AS c LEFT JOIN attachments AS a ON a.id = c.ref
WHERE c.thread_id = @thread_id ORDER BY c.created_at, c.ref;

-- Copies still in the environment the conversation runs in, for the owner to see.
-- name: ListLeftCopies :many
SELECT c.ref, c.created_at, CAST(COALESCE(a.name, '') AS TEXT) AS name
FROM orb_withheld_copies AS c JOIN threads AS t ON t.id = c.thread_id AND t.orb_id = c.orb_id
LEFT JOIN attachments AS a ON a.id = c.ref
WHERE c.thread_id = @thread_id AND EXISTS (SELECT 1 FROM withheld_attachments AS w WHERE w.ref = c.ref AND w.released = 0)
ORDER BY c.created_at, c.ref;

-- name: DeleteOrbWithheldCopy :exec
DELETE FROM orb_withheld_copies WHERE thread_id = @thread_id AND orb_id = @orb_id AND ref = @ref;
