-- +goose Up
-- 主人给子 agent 的插话（T28）。子 agent 有自己的会话与队列，发出去就收不回来：读到之前在它的页面上照这里显示，里面的图之后又打了码时
-- 据此告诉主人发给了谁。
CREATE TABLE subagent_steers (
    key         TEXT PRIMARY KEY,
    thread_id   TEXT NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    subagent_id TEXT NOT NULL,
    message     TEXT NOT NULL,                      -- 发给 Core 的正文，含附件块
    images      INTEGER NOT NULL,                   -- 内联图片数
    refs        TEXT NOT NULL,                      -- JSON 数组：带着的附件与内联图片的来源
    revoked     INTEGER NOT NULL DEFAULT 0 CHECK (revoked IN (0, 1)), -- 打码之后 orb 里的副本已经删掉
    created_at  INTEGER NOT NULL
) WITHOUT ROWID;
CREATE INDEX subagent_steers_thread ON subagent_steers (thread_id, subagent_id, created_at);

-- +goose Down
DROP TABLE subagent_steers;
