-- +goose Up
-- Space 协调者可以改和完成所属项目的任何待办（不只是它登记的）。来源（origin、source_thread_id）不变，另记谁动过：
--   revision        每次改文字、完成、重新打开、换承接线程时加一；协调者写入时核对，不符就拒绝。
--   source_space    登记它的 source_thread_id 是 Space 协调对话。
--   done_space      勾选它的 done_thread_id 是 Space 协调对话。
--   edited_*        最后改文字、完成或重新打开它的一方（交付自动完成不算）；edited_thread_id 不设外键，线程删除后保留。
--   space_edited_at 协调者最近一次改文字的时间；之后主人再改也不清空，当前文字里仍可能有协调者写的字。
ALTER TABLE project_todos ADD COLUMN revision INTEGER NOT NULL DEFAULT 0;
ALTER TABLE project_todos ADD COLUMN source_space INTEGER NOT NULL DEFAULT 0;
ALTER TABLE project_todos ADD COLUMN done_space INTEGER NOT NULL DEFAULT 0;
ALTER TABLE project_todos ADD COLUMN edited_by TEXT CHECK (edited_by IN ('owner', 'assistant', 'agent', 'space'));
ALTER TABLE project_todos ADD COLUMN edited_thread_id TEXT;
ALTER TABLE project_todos ADD COLUMN edited_at INTEGER;
ALTER TABLE project_todos ADD COLUMN space_edited_at INTEGER;

-- 协调者的每次改动（文字已脱敏）：主人据此看到修改前的文字。只记协调者的，主人自己的改动不留旧文。
CREATE TABLE project_todo_space_edits (
    id          INTEGER PRIMARY KEY,
    todo_id     TEXT    NOT NULL REFERENCES project_todos (id) ON DELETE CASCADE,
    thread_id   TEXT    NOT NULL,                                                  -- 协调对话（不设外键）
    at          INTEGER NOT NULL,
    action      TEXT    NOT NULL CHECK (action IN ('text', 'done', 'reopen')),
    before_text TEXT,                                                              -- 只有 action = text 时有
    after_text  TEXT,
    basis       TEXT    NOT NULL DEFAULT ''                                        -- 协调者写的依据
);
CREATE INDEX project_todo_space_edits_todo ON project_todo_space_edits (todo_id, id);

-- +goose Down
DROP TABLE project_todo_space_edits;
ALTER TABLE project_todos DROP COLUMN space_edited_at;
ALTER TABLE project_todos DROP COLUMN edited_at;
ALTER TABLE project_todos DROP COLUMN edited_thread_id;
ALTER TABLE project_todos DROP COLUMN edited_by;
ALTER TABLE project_todos DROP COLUMN done_space;
ALTER TABLE project_todos DROP COLUMN source_space;
ALTER TABLE project_todos DROP COLUMN revision;
