-- name: ListProjectRules :many
SELECT * FROM project_rules WHERE project_id = ? ORDER BY created_at, id;

-- name: ListActiveProjectRules :many
SELECT * FROM project_rules WHERE project_id = ? AND state = 'active' ORDER BY created_at, id;

-- name: GetProjectRule :one
SELECT * FROM project_rules WHERE id = @id AND project_id = @project_id;

-- name: InsertProjectRule :exec
INSERT INTO project_rules (id, project_id, text, topic, scope, space_id, state, phrases, proposed_by, created_at, updated_at, decided_at)
VALUES (@id, @project_id, @text, @topic, @scope, sqlc.narg(space_id), @state, @phrases, sqlc.narg(proposed_by), @now, @now, sqlc.narg(decided_at));

-- name: UpdateProjectRule :execrows
UPDATE project_rules SET text = @text, topic = @topic, scope = @scope, space_id = sqlc.narg(space_id), state = @state,
    rev = rev + 1, updated_at = @now, decided_at = COALESCE(decided_at, @now)
WHERE id = @id AND project_id = @project_id AND rev = @rev;

-- name: DeleteProjectRule :execrows
DELETE FROM project_rules WHERE id = @id AND project_id = @project_id;

-- name: ListProjectRuleSources :many
SELECT s.* FROM project_rule_sources AS s JOIN project_rules AS r ON r.id = s.rule_id
WHERE r.project_id = ? ORDER BY s.said_at, s.id;

-- name: InsertProjectRuleSource :exec
INSERT INTO project_rule_sources (id, rule_id, kind, quote, said_by, thread_id, ref, said_at, verified, created_at)
VALUES (@id, @rule_id, @kind, @quote, @said_by, sqlc.narg(thread_id), @ref, sqlc.narg(said_at), @verified, @created_at);
