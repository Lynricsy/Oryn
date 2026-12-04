-- Home-page slash command menu: last non-builtin command list reported by a work thread of each project (migration 0093).

-- name: UpsertSlashCommandCache :exec
INSERT INTO slash_command_cache (project_id, thread_id, commands, updated_at)
VALUES (@project_id, @thread_id, @commands, @updated_at)
ON CONFLICT (project_id) DO UPDATE SET thread_id = excluded.thread_id, commands = excluded.commands, updated_at = excluded.updated_at;

-- name: GetSlashCommandCache :one
SELECT * FROM slash_command_cache WHERE project_id = @project_id;
