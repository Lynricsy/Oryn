-- Tagged deliveries as they were written to the agent: which transcript message is this delivery's.

-- The first write counts: a rewrite of the same delivery, or the auto-resume that carries on its tag, keeps that row.
-- name: InsertTaggedInput :exec
INSERT INTO tagged_inputs (thread_id, tag, anchor, sha, written_at) VALUES (@thread_id, @tag, @anchor, @sha, @written_at)
ON CONFLICT (thread_id, tag) DO NOTHING;

-- The deliveries whose text equals this one's, in the order they were written (this one included).
-- name: ListTaggedInputs :many
SELECT i.* FROM tagged_inputs AS t JOIN tagged_inputs AS i ON i.thread_id = t.thread_id AND i.sha = t.sha
WHERE t.thread_id = @thread_id AND t.tag = @tag ORDER BY i.id;

-- Keeps the ones a report registration or a message between Spaces still waits for.
-- name: PruneTaggedInputs :exec
DELETE FROM tagged_inputs WHERE tagged_inputs.thread_id = @thread_id AND tagged_inputs.written_at < @before
  AND tagged_inputs.tag NOT IN (SELECT gen FROM thread_reports)
  AND tagged_inputs.tag NOT IN (SELECT m.id FROM space_messages AS m WHERE m.settled_at IS NULL);
