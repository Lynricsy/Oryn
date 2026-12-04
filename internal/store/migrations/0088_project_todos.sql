-- +goose Up
-- 项目待办：属于项目的待办清单（不属于任何线程）。thread_id 是承接它的线程（线程删除时置空）；
-- origin = agent 时 source_thread_id 是登记它的线程（不设外键，线程删除后保留 id）。
CREATE TABLE project_todos (
    id               TEXT    PRIMARY KEY,                                          -- ptd_<ULID>
    project_id       TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    text             TEXT    NOT NULL,
    position         INTEGER NOT NULL,                                             -- 未完成项的排序（升序）；完成后保留原值
    done_at          INTEGER,                                                      -- NULL = 未完成
    thread_id        TEXT    REFERENCES threads (id) ON DELETE SET NULL,
    origin           TEXT    NOT NULL CHECK (origin IN ('owner', 'assistant', 'agent')),
    source_thread_id TEXT,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);
CREATE INDEX project_todos_project ON project_todos (project_id, done_at, position);
CREATE INDEX project_todos_thread  ON project_todos (thread_id) WHERE thread_id IS NOT NULL;

-- +goose Down
DROP TABLE project_todos;
