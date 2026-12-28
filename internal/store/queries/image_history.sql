-- Whether this thread's agent got, or is about to get, one of these versions of an image: refs are attachment ids, library file ids
-- and draft item keys. files holds only the ids: a message names them in its attachment block.
-- name: HasSentImage :one
SELECT EXISTS (
    SELECT 1 FROM json_each(CAST(@refs AS TEXT)) AS r
    WHERE EXISTS (SELECT 1 FROM sent_images AS s, json_each(s.refs) AS v
            WHERE s.thread_id = CAST(@thread_id AS TEXT) AND v.value = r.value AND s.outcome NOT IN ('unknown', 'seen'))
        OR EXISTS (SELECT 1 FROM thread_sends AS o WHERE o.thread_id = CAST(@thread_id AS TEXT) AND o.frame IS NOT NULL
            AND (instr(CAST(o.frame AS BLOB), CAST('"' || r.value || '"' AS BLOB)) > 0
                OR EXISTS (SELECT 1 FROM json_each(o.attachments) AS v WHERE v.value = r.value)))
        OR EXISTS (SELECT 1 FROM subagent_steers AS g, json_each(g.refs) AS v
            WHERE g.thread_id = CAST(@thread_id AS TEXT) AND v.value = r.value AND g.outcome NOT IN ('removed', 'resent', 'returned', 'unknown', 'discarded'))
) OR EXISTS (
    SELECT 1 FROM entries AS e, json_each(CAST(@files AS TEXT)) AS f
    WHERE e.thread_id = CAST(@thread_id AS TEXT) AND e.type = 'message'
        AND instr(CAST(e.payload AS BLOB), CAST(f.value AS BLOB)) > 0
) AS sent;

-- Whether one of these versions may have reached an agent some other way: written to an environment, sent with an unclear outcome,
-- or used by another conversation.
-- name: MayHaveSentImage :one
SELECT EXISTS (
    SELECT 1 FROM json_each(CAST(@refs AS TEXT)) AS r
    WHERE EXISTS (SELECT 1 FROM orb_attachment_copies AS c WHERE c.ref = r.value)
        OR EXISTS (SELECT 1 FROM sent_images AS s, json_each(s.refs) AS v WHERE v.value = r.value)
        OR EXISTS (SELECT 1 FROM subagent_steers AS g, json_each(g.refs) AS v WHERE v.value = r.value)
        OR EXISTS (SELECT 1 FROM attachment_grants AS a WHERE a.attachment_id = r.value)
        OR EXISTS (SELECT 1 FROM attachments AS a WHERE a.id = r.value AND a.thread_id <> CAST(@thread_id AS TEXT))
) AS maybe;

-- Every attachment and library file with exactly these bytes, whoever owns it.
-- name: ListFilesBySum :many
SELECT a.id FROM attachments AS a WHERE a.sha256 = @sha256
UNION ALL
SELECT f.id FROM assistant_files AS f WHERE f.sha256 = @sha256;

-- The images in a thread's transcript.
-- name: ListThreadBlobs :many
SELECT sha256 FROM blob_refs WHERE thread_id = @thread_id;

-- Whether one of these is a library file that stays when the draft no longer uses it (an upload made for this draft does not).
-- name: HasLibraryOriginal :one
SELECT EXISTS (
    SELECT 1 FROM assistant_files AS f, json_each(CAST(@refs AS TEXT)) AS r
    WHERE f.id = r.value AND (f.bound = 1 OR f.scope = 'shared' OR f.source <> 'upload' OR f.thread_id IS NOT NULLIF(CAST(@thread_id AS TEXT), 'home'))
) AS kept;
