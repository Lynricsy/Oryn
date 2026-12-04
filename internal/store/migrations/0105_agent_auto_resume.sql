-- +goose Up
-- Issue #9：agent 回合中途崩溃、orbd 重启 agent 后，Core 是否自动续跑被打断的一轮（每轮至多一次）。
-- owner.agent_auto_resume：全局开关（缺省开启）。
ALTER TABLE owner ADD COLUMN agent_auto_resume INTEGER NOT NULL DEFAULT 1 CHECK (agent_auto_resume IN (0, 1));
-- projects.agent_auto_resume：项目覆盖；NULL = 继承全局。
ALTER TABLE projects ADD COLUMN agent_auto_resume BOOLEAN CHECK (agent_auto_resume IN (0, 1));

-- +goose Down
ALTER TABLE projects DROP COLUMN agent_auto_resume;
ALTER TABLE owner DROP COLUMN agent_auto_resume;
