-- Spaces (M9): name + goal + optional project + one coordinator chat thread.

-- name: CreateSpace :exec
INSERT INTO spaces (id, name, goal, icon, project_id, thread_id, created_at, updated_at)
VALUES (@id, @name, @goal, @icon, @project_id, @thread_id, @created_at, @updated_at);

-- name: GetSpace :one
SELECT * FROM spaces WHERE id = @id;

-- name: GetSpaceByName :one
SELECT * FROM spaces WHERE name = @name;

-- The space whose chat is this thread.
-- name: GetSpaceByThread :one
SELECT * FROM spaces WHERE thread_id = @thread_id;

-- Unarchived spaces unless include_archived is true.
-- name: ListSpaces :many
SELECT * FROM spaces
WHERE CAST(@include_archived AS BOOLEAN) OR archived_at IS NULL
ORDER BY name;

-- Every space with its project's name, its coordinator chat's state and its number of unarchived work threads; spaces
-- without a project, without threads or whose chat was never used are included.
-- name: ListSpaceOverviews :many
SELECT s.id, s.name, s.goal, s.project_id, p.name AS project_name, s.thread_id, t.state AS coordinator_state, s.archived_at,
    (SELECT COUNT(*) FROM threads w WHERE w.space_id = s.id AND w.kind = 'work' AND w.archived_at IS NULL) AS thread_count,
    (SELECT COUNT(*) FROM threads w WHERE w.space_id = s.id AND w.kind = 'work' AND w.archived_at IS NULL AND w.state = 'working') AS working_count
FROM spaces s
JOIN threads t ON t.id = s.thread_id
LEFT JOIN projects p ON p.id = s.project_id
ORDER BY s.name;

-- Full write-back (the service reads, merges, writes), except the icon and the notification level: AdoptSpaceIcon may fill
-- the icon between that read and this write, so it is only written when set_icon is true; a NULL notify_level keeps the row's.
-- name: UpdateSpace :execrows
UPDATE spaces SET name = @name, goal = @goal,
    icon = CASE WHEN CAST(@set_icon AS BOOLEAN) THEN @icon ELSE icon END, project_id = @project_id, notify_level = COALESCE(sqlc.narg('notify_level'), notify_level),
    review_mode = COALESCE(sqlc.narg('review_mode'), review_mode),
    archived_at = @archived_at,
    updated_at = @updated_at
WHERE id = @id;

-- Fill the icon only while the space has none (auto-adopted from a title card; never overrides a manual pick).
-- name: AdoptSpaceIcon :execrows
UPDATE spaces SET icon = @icon, updated_at = @updated_at
WHERE id = @id AND (icon IS NULL OR icon = '');

-- name: DeleteSpace :execrows
DELETE FROM spaces WHERE id = @id;
