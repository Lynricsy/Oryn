-- M49 (0113): owner memory change log and local topic text versions (ownermem/history.go, ownermem/versions.go).

-- name: InsertOwnerMemoryChange :exec
INSERT INTO owner_memory_changes (id, at, run_id, kind, actor, topic_id, fact_id, thread_id, subject, before, after, undoable)
VALUES (@id, @at, sqlc.narg(run_id), @kind, @actor, sqlc.narg(topic_id), sqlc.narg(fact_id), sqlc.narg(thread_id),
        sqlc.narg(subject), sqlc.narg(before), sqlc.narg(after), @undoable);

-- name: GetOwnerMemoryChange :one
SELECT * FROM owner_memory_changes WHERE id = @id;

-- Ids are monotonic ULIDs, so id order is time order; an empty @before starts from the newest.
-- name: ListOwnerMemoryChanges :many
SELECT * FROM owner_memory_changes
WHERE CAST(@before AS TEXT) = '' OR id < CAST(@before AS TEXT)
ORDER BY id DESC LIMIT @lim;

-- name: MarkOwnerMemoryChangeUndone :execrows
UPDATE owner_memory_changes SET undone_at = @undone_at WHERE id = @id AND undoable = 1 AND undone_at IS NULL;

-- Keep 90 days and at most 1000 rows.
-- name: PruneOwnerMemoryChanges :exec
DELETE FROM owner_memory_changes
WHERE owner_memory_changes.at < @cutoff
   OR owner_memory_changes.id NOT IN (SELECT k.id FROM owner_memory_changes k ORDER BY k.id DESC LIMIT 1000);

-- name: InsertOwnerMemoryTopicVersion :exec
INSERT INTO owner_memory_topic_versions (id, model_id, content, content_hash, captured_at, source)
VALUES (@id, @model_id, @content, @content_hash, @captured_at, @source);

-- The newest version of every topic (hash dedup).
-- name: ListLatestOwnerMemoryTopicVersions :many
SELECT v.id, v.model_id, v.content, v.content_hash, v.captured_at, v.source, v.purged_at
FROM owner_memory_topic_versions v
WHERE v.id = (SELECT w.id FROM owner_memory_topic_versions w WHERE w.model_id = v.model_id
              ORDER BY w.captured_at DESC, w.id DESC LIMIT 1);

-- name: ListOwnerMemoryTopicVersions :many
SELECT * FROM owner_memory_topic_versions WHERE model_id = @model_id ORDER BY captured_at DESC, id DESC;

-- name: GetOwnerMemoryTopicVersion :one
SELECT * FROM owner_memory_topic_versions WHERE id = @id;

-- name: CountOwnerMemoryTopicVersions :many
SELECT model_id, COUNT(*) AS n FROM owner_memory_topic_versions GROUP BY model_id;

-- Keep the newest 8 versions of a topic and drop those older than @cutoff; never the newest one or the pinned one.
-- name: PruneOwnerMemoryTopicVersions :exec
DELETE FROM owner_memory_topic_versions
WHERE owner_memory_topic_versions.model_id = @model_id
  AND owner_memory_topic_versions.id != COALESCE((SELECT t.pinned_version_id FROM owner_memory_topics t WHERE t.model_id = @model_id), '')
  AND (owner_memory_topic_versions.id NOT IN (SELECT w.id FROM owner_memory_topic_versions w WHERE w.model_id = @model_id
                                              ORDER BY w.captured_at DESC, w.id DESC LIMIT 8)
       OR (owner_memory_topic_versions.captured_at < @cutoff
           AND owner_memory_topic_versions.id NOT IN (SELECT w.id FROM owner_memory_topic_versions w WHERE w.model_id = @model_id
                                                      ORDER BY w.captured_at DESC, w.id DESC LIMIT 1)));

-- The forget floor: clear the text of every version (metadata stays).
-- name: PurgeOwnerMemoryTopicVersions :exec
UPDATE owner_memory_topic_versions SET content = NULL, purged_at = @purged_at WHERE purged_at IS NULL;

-- name: ClearOwnerMemoryTopicPins :exec
UPDATE owner_memory_topics SET pinned_version_id = NULL WHERE pinned_version_id IS NOT NULL;

-- name: SetOwnerMemoryTopicPin :execrows
UPDATE owner_memory_topics SET pinned_version_id = sqlc.narg(pinned_version_id) WHERE model_id = @model_id;

-- name: SetOwnerMemoryTopicStatus :execrows
UPDATE owner_memory_topics SET status = @status, updated_at = @updated_at WHERE model_id = @model_id;

-- name: CountActiveOwnerMemoryTopics :one
SELECT COUNT(*) FROM owner_memory_topics WHERE status = 'active';
