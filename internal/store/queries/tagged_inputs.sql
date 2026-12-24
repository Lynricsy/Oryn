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

-- It certainly never ran. sha guards against the auto-resume, whose text differs from the delivery it carries on.
-- name: FailTaggedInput :exec
UPDATE tagged_inputs SET failed = @failed WHERE thread_id = @thread_id AND tag = @tag AND sha = @sha;

-- The owner edited it while it waited in the agent's queue.
-- name: EditTaggedInput :exec
UPDATE tagged_inputs SET sha = @sha WHERE thread_id = @thread_id AND tag = @tag;

-- Keeps the ones a report registration or a message between Spaces still waits for.
-- name: PruneTaggedInputs :exec
DELETE FROM tagged_inputs WHERE tagged_inputs.thread_id = @thread_id AND tagged_inputs.written_at < @before
  AND tagged_inputs.tag NOT IN (SELECT gen FROM thread_reports)
  AND tagged_inputs.tag NOT IN (SELECT m.id FROM space_messages AS m WHERE m.settled_at IS NULL);
