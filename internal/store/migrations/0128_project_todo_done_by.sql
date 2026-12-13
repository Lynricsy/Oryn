-- +goose Up
-- orb 内 agent 用 `oryn todo done` 勾选的待办：done_thread_id 是勾选它的线程（不设外键，线程删除后保留 id），
-- done_commit 是 agent 附上的、证明它已完成的提交哈希（小写十六进制）。主人勾选、交付自动完成与重新打开时都为 NULL。
ALTER TABLE project_todos ADD COLUMN done_thread_id TEXT;
ALTER TABLE project_todos ADD COLUMN done_commit TEXT;

-- +goose Down
ALTER TABLE project_todos DROP COLUMN done_commit;
ALTER TABLE project_todos DROP COLUMN done_thread_id;
