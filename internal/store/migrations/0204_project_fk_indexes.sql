-- +goose Up
-- 删除项目时，按项目查找要解绑的归档和要级联删除的工作状态、对话密钥。
CREATE INDEX workspace_archives_project ON workspace_archives (project_id) WHERE project_id IS NOT NULL;
CREATE INDEX thread_work_states_project ON thread_work_states (project_id);
CREATE INDEX chat_secrets_project ON chat_secrets (project_id) WHERE project_id IS NOT NULL;

-- +goose Down
DROP INDEX chat_secrets_project;
DROP INDEX thread_work_states_project;
DROP INDEX workspace_archives_project;
