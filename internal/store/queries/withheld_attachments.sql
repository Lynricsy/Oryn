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

-- A copy is, or is about to be, on the environment's disk. Recorded before and after writing it.
-- name: NoteOrbCopy :exec
INSERT INTO orb_attachment_copies (thread_id, orb_id, dir, ref, state, delivered_at) VALUES (@thread_id, @orb_id, @dir, @ref, 0, @delivered_at)
ON CONFLICT (thread_id, orb_id, dir, ref) DO UPDATE SET state = 0, delivered_at = excluded.delivered_at;

-- Delivered to an environment that can no longer be reached, still in Oryn and still sendable: put back at the same path in its replacement.
-- name: ListRestorableOrbCopies :many
SELECT c.thread_id, c.dir, c.ref FROM orb_attachment_copies AS c JOIN attachments AS a ON a.id = c.ref
WHERE c.orb_id = @orb_id AND c.state = 0 AND NOT EXISTS (SELECT 1 FROM withheld_attachments AS w WHERE w.ref = c.ref AND w.released = 0)
ORDER BY c.thread_id, c.dir, c.ref;

-- What a copied environment holds: everything delivered in the source environment, also what was deleted there after the snapshot.
-- name: AddCopiedOrbCopies :exec
INSERT INTO orb_attachment_copies (thread_id, orb_id, dir, ref, delivered_at)
SELECT CAST(@fork_id AS TEXT), CAST(@orb_id AS TEXT), d.dir, d.ref, CAST(@delivered_at AS INTEGER) FROM (
    SELECT c.dir, c.ref FROM orb_attachment_copies AS c WHERE c.orb_id = CAST(@source_orb AS TEXT)
    UNION SELECT t.id, a.id FROM threads AS t
    JOIN attachments AS a ON a.thread_id = t.id OR a.id IN (SELECT g.attachment_id FROM attachment_grants AS g WHERE g.thread_id = t.id)
    WHERE t.orb_id = CAST(@source_orb AS TEXT) OR t.id = CAST(@source_id AS TEXT)) AS d
WHERE true ON CONFLICT DO NOTHING;

-- The threads moved to @to_orb, whose disk came from @from_orb and may be older than the last deletion there: every copy counts as present
-- again. Environments saved before copies were recorded have no rows; there everything attached to the thread does.
-- name: CarryOrbCopies :exec
INSERT INTO orb_attachment_copies (thread_id, orb_id, dir, ref, delivered_at)
SELECT d.thread_id, CAST(@to_orb AS TEXT), d.dir, d.ref, d.delivered_at FROM (
    SELECT c.thread_id, c.dir, c.ref, c.delivered_at FROM orb_attachment_copies AS c WHERE c.orb_id = CAST(@from_orb AS TEXT)
    UNION SELECT t.id, t.id, a.id, a.created_at * 1000000 FROM threads AS t
    JOIN attachments AS a ON a.thread_id = t.id OR a.id IN (SELECT g.attachment_id FROM attachment_grants AS g WHERE g.thread_id = t.id)
    WHERE t.orb_id = CAST(@to_orb AS TEXT) AND NOT EXISTS (SELECT 1 FROM orb_attachment_copies AS n WHERE n.orb_id = CAST(@from_orb AS TEXT) AND n.thread_id = t.id)
    UNION SELECT t.id, a.thread_id, a.id, a.created_at * 1000000 FROM threads AS t
    JOIN attachment_grants AS g ON g.thread_id = t.id JOIN attachments AS a ON a.id = g.attachment_id AND a.thread_id IS NOT NULL
    WHERE t.orb_id = CAST(@to_orb AS TEXT) AND NOT EXISTS (SELECT 1 FROM orb_attachment_copies AS n WHERE n.orb_id = CAST(@from_orb AS TEXT) AND n.thread_id = t.id)) AS d
WHERE true ON CONFLICT (thread_id, orb_id, dir, ref) DO UPDATE SET state = 0;

-- Copies that must go: withheld and not deleted yet. Threads sharing an environment can read each other's, and the one that owns the copy
-- may not be running.
-- name: ListWithheldOrbCopies :many
SELECT c.thread_id, c.orb_id, c.dir, c.ref, c.delivered_at FROM orb_attachment_copies AS c
WHERE (c.thread_id = @thread_id OR c.orb_id = (SELECT t.orb_id FROM threads AS t WHERE t.id = @thread_id)) AND c.state < 2 AND EXISTS (SELECT 1 FROM withheld_attachments AS w WHERE w.ref = c.ref AND w.released = 0)
ORDER BY c.delivered_at, c.ref, c.dir;

-- name: SetOrbCopyState :exec
UPDATE orb_attachment_copies SET state = @state
WHERE thread_id = @thread_id AND orb_id = @orb_id AND dir = @dir AND ref = @ref AND delivered_at = @delivered_at;

-- The withheld copies in the environment the conversation runs in, for the owner to see. Library files of other conversations are left out.
-- name: ListOrbCopyStates :many
SELECT c.ref, c.state, c.delivered_at, CAST(COALESCE(a.name, '') AS TEXT) AS name
FROM orb_attachment_copies AS c JOIN threads AS t ON t.id = c.thread_id AND t.orb_id = c.orb_id
LEFT JOIN attachments AS a ON a.id = c.ref
WHERE c.thread_id = @thread_id AND EXISTS (SELECT 1 FROM withheld_attachments AS w WHERE w.ref = c.ref AND w.released = 0)
UNION ALL
SELECT f.id, COALESCE(h.state, 0), f.created_at * 1000000, f.name
FROM threads AS t JOIN assistant_files AS f ON f.thread_id = t.id
    OR EXISTS (SELECT 1 FROM sent_images AS s, json_each(s.refs) AS r WHERE s.thread_id = t.id AND r.value = f.id)
LEFT JOIN host_library_copies AS h ON h.orb_id = t.orb_id AND h.ref = f.id
WHERE t.id = @thread_id AND t.orb_id IS NOT NULL AND t.kind IN ('assistant', 'space')
AND EXISTS (SELECT 1 FROM withheld_attachments AS w WHERE w.ref = f.id AND w.released = 0)
ORDER BY 3, 1;

-- Library files the coordinator host may still hold although they are withheld.
-- name: ListWithheldOnHost :many
SELECT DISTINCT w.ref FROM withheld_attachments AS w WHERE w.released = 0 AND w.ref GLOB 'afl_*'
AND NOT EXISTS (SELECT 1 FROM host_library_copies AS h WHERE h.orb_id = CAST(@orb_id AS TEXT) AND h.ref = w.ref AND h.state = 2);

-- name: SetHostCopyState :exec
INSERT INTO host_library_copies (orb_id, ref, state) VALUES (@orb_id, @ref, @state)
ON CONFLICT (orb_id, ref) DO UPDATE SET state = excluded.state;

-- name: ListHostCopies :many
SELECT ref FROM host_library_copies WHERE orb_id = @orb_id;

-- name: DeleteHostCopy :exec
DELETE FROM host_library_copies WHERE orb_id = @orb_id AND ref = @ref;

-- A saved environment still holds its copies: restoring it brings them back.
-- name: DeleteCopiesOfDeletedOrbs :exec
DELETE FROM orb_attachment_copies WHERE orb_id IN (SELECT o.id FROM orbs AS o WHERE o.state = 'deleted'
    AND NOT EXISTS (SELECT 1 FROM workspace_archives AS w WHERE w.orb_id = o.id AND w.state IN ('exporting', 'verifying', 'ready')));
