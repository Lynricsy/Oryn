-- Open todos first in position order, then completed ones newest first.
-- name: ListProjectTodos :many
SELECT * FROM project_todos WHERE project_id = @project_id
ORDER BY done_at IS NOT NULL, CASE WHEN done_at IS NULL THEN position END, done_at DESC, id;

-- name: GetProjectTodo :one
SELECT * FROM project_todos WHERE id = @id AND project_id = @project_id;

-- name: CountProjectTodos :one
SELECT COUNT(*) FROM project_todos WHERE project_id = @project_id;

-- name: MaxProjectTodoPosition :one
SELECT CAST(COALESCE(MAX(position), 0) AS INTEGER) FROM project_todos WHERE project_id = @project_id;

-- name: InsertProjectTodo :exec
INSERT INTO project_todos (id, project_id, text, position, origin, source_thread_id, created_at, updated_at)
VALUES (@id, @project_id, @text, @position, @origin, sqlc.narg(source_thread_id), @created_at, @updated_at);

-- Writes back the mutable columns of one row.
-- name: UpdateProjectTodo :execrows
UPDATE project_todos SET text = @text, position = @position, done_at = sqlc.narg(done_at), thread_id = sqlc.narg(thread_id),
    done_thread_id = sqlc.narg(done_thread_id), done_commit = sqlc.narg(done_commit), updated_at = @updated_at
WHERE id = @id AND project_id = @project_id;

-- name: SetProjectTodoPosition :exec
UPDATE project_todos SET position = @position, updated_at = @updated_at WHERE id = @id AND project_id = @project_id;

-- name: DeleteProjectTodo :execrows
DELETE FROM project_todos WHERE id = @id AND project_id = @project_id;

-- name: DeleteDoneProjectTodos :execrows
DELETE FROM project_todos WHERE project_id = @project_id AND done_at IS NOT NULL;

-- Links an open todo to the thread that works on it.
-- name: LinkProjectTodoThread :execrows
UPDATE project_todos SET thread_id = @thread_id, updated_at = @updated_at
WHERE id = @id AND project_id = @project_id AND done_at IS NULL;

-- Completes the open todos linked to a shipped thread; returns their projects.
-- name: CompleteProjectTodosByThread :many
UPDATE project_todos SET done_at = @done_at, updated_at = @done_at
WHERE thread_id = @thread_id AND done_at IS NULL
RETURNING project_id;
