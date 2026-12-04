-- Issue #9: auto-resume a turn interrupted by an agent crash (global switch + per-project override).

-- name: GetOwnerAgentAutoResume :one
SELECT agent_auto_resume FROM owner WHERE id = 1;

-- name: SetOwnerAgentAutoResume :execrows
UPDATE owner SET agent_auto_resume = @agent_auto_resume WHERE id = 1;

-- NULL = inherit the global switch.
-- name: SetProjectAgentAutoResume :exec
UPDATE projects SET agent_auto_resume = sqlc.narg(agent_auto_resume), updated_at = @updated_at WHERE id = @id;

-- Effective value for a thread: its project's override, else the owner's switch, else on (no owner yet).
-- No row = the thread does not exist.
-- name: GetThreadAgentAutoResume :one
SELECT CAST(COALESCE(p.agent_auto_resume, (SELECT o.agent_auto_resume FROM owner o WHERE o.id = 1), 1) AS INTEGER) AS enabled
FROM threads t LEFT JOIN projects p ON p.id = t.project_id
WHERE t.id = @id;
