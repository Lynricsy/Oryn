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
INSERT INTO project_todos (id, project_id, text, position, origin, source_thread_id, source_space, created_at, updated_at)
VALUES (@id, @project_id, @text, @position, @origin, sqlc.narg(source_thread_id), @source_space, @created_at, @updated_at);

-- Writes back the mutable columns of one row.
-- name: UpdateProjectTodo :execrows
UPDATE project_todos SET text = @text, position = @position, done_at = sqlc.narg(done_at), thread_id = sqlc.narg(thread_id),
    done_thread_id = sqlc.narg(done_thread_id), done_commit = sqlc.narg(done_commit), done_space = @done_space,
    edited_by = sqlc.narg(edited_by), edited_thread_id = sqlc.narg(edited_thread_id), edited_at = sqlc.narg(edited_at),
    space_edited_at = sqlc.narg(space_edited_at), revision = revision + 1, updated_at = @updated_at
WHERE id = @id AND project_id = @project_id;

-- name: SetProjectTodoPosition :exec
UPDATE project_todos SET position = @position, updated_at = @updated_at WHERE id = @id AND project_id = @project_id;

-- name: DeleteProjectTodo :execrows
DELETE FROM project_todos WHERE id = @id AND project_id = @project_id;

-- name: DeleteDoneProjectTodos :execrows
DELETE FROM project_todos WHERE project_id = @project_id AND done_at IS NOT NULL;

-- name: DeleteDoneProjectTodosByIDs :execrows
DELETE FROM project_todos
WHERE project_id = @project_id AND done_at IS NOT NULL AND id IN (sqlc.slice('ids'));

-- name: CountDoneProjectTodosByIDs :one
SELECT COUNT(*) FROM project_todos
WHERE project_id = @project_id AND done_at IS NOT NULL AND id IN (sqlc.slice('ids'));

-- Links an open todo to the thread that works on it.
-- name: LinkProjectTodoThread :execrows
UPDATE project_todos SET thread_id = @thread_id, revision = revision + 1, updated_at = @updated_at
WHERE id = @id AND project_id = @project_id AND done_at IS NULL;

-- Completes the open todos linked to a shipped thread; returns their projects.
-- name: CompleteProjectTodosByThread :many
UPDATE project_todos SET done_at = @done_at, revision = revision + 1, updated_at = @done_at
WHERE thread_id = @thread_id AND done_at IS NULL
RETURNING project_id;

-- One change made by a Space coordinator (texts already redacted by the caller).
-- name: InsertProjectTodoSpaceEdit :exec
INSERT INTO project_todo_space_edits (todo_id, thread_id, at, action, before_text, after_text, basis)
VALUES (@todo_id, @thread_id, @at, @action, sqlc.narg(before_text), sqlc.narg(after_text), @basis);

-- Every coordinator conversation that changed a todo of this project.
-- name: ListProjectTodoSpaceEditors :many
SELECT DISTINCT e.thread_id FROM project_todo_space_edits e JOIN project_todos t ON t.id = e.todo_id
WHERE t.project_id = @project_id;

-- Oldest first.
-- name: ListProjectTodoSpaceEdits :many
SELECT * FROM project_todo_space_edits WHERE todo_id = @todo_id ORDER BY id;
