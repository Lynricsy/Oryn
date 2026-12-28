-- Tagged deliveries as they were written to the agent: which transcript message is this delivery's.

-- The first write counts: a rewrite of the same delivery, or the auto-resume that carries on its tag, keeps that row.
-- A delivery that never ran may be delivered again under its tag.
-- name: InsertTaggedInput :exec
INSERT INTO tagged_inputs (thread_id, tag, anchor, sha, written_at) VALUES (@thread_id, @tag, @anchor, @sha, @written_at)
ON CONFLICT (thread_id, tag) DO UPDATE SET anchor = excluded.anchor, sha = excluded.sha, written_at = excluded.written_at, failed = NULL
WHERE tagged_inputs.failed IS NOT NULL;

-- This delivery and the others with the same text that may have run.
-- name: ListTaggedInputs :many
SELECT i.* FROM tagged_inputs AS t JOIN tagged_inputs AS i ON i.thread_id = t.thread_id AND i.sha = t.sha
WHERE t.thread_id = @thread_id AND t.tag = @tag AND (i.tag = t.tag OR i.failed IS NULL) ORDER BY i.anchor, i.tag;

-- The delivery a transcript message came from; the latest one when several had the same text.
-- name: GetTaggedInputBySha :one
SELECT * FROM tagged_inputs WHERE thread_id = @thread_id AND sha = @sha ORDER BY written_at DESC, tag DESC LIMIT 1;

-- It certainly never ran. sha guards against the auto-resume, whose text differs from the delivery it carries on.
-- name: FailTaggedInput :exec
UPDATE tagged_inputs SET failed = @failed WHERE thread_id = @thread_id AND tag = @tag AND sha = @sha;

-- The owner edited it while it waited in the agent's queue.
-- name: EditTaggedInput :exec
UPDATE tagged_inputs SET sha = @sha WHERE thread_id = @thread_id AND tag = @tag;

-- Keeps the ones a report registration still needs (the dispatch, and the reports, notes and corrections about it), and the
-- messages between Spaces that are not settled or not confirmed.
-- name: PruneTaggedInputs :exec
DELETE FROM tagged_inputs WHERE tagged_inputs.thread_id = @thread_id AND tagged_inputs.written_at < @before
  AND NOT EXISTS (SELECT 1 FROM thread_reports AS r WHERE r.thread_id = tagged_inputs.thread_id AND r.gen = tagged_inputs.tag)
  AND NOT EXISTS (SELECT 1 FROM thread_reports AS r WHERE r.report_to = tagged_inputs.thread_id
    AND tagged_inputs.tag IN (r.gen, r.gen || '_update', r.note_key))
  AND NOT EXISTS (SELECT 1 FROM space_messages AS m WHERE m.id = tagged_inputs.tag AND (m.settled_at IS NULL OR m.unconfirmed = 1));
