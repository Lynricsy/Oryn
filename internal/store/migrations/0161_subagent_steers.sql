-- +goose Up
-- 主人给子 agent 的插话（T28）：子 agent 有自己的会话与队列，读到之前图片又打了码时据此撤回，撤不回的据此告诉主人发给了谁。
-- key 随命令交给 Core（orynKey），正文相同的几条靠它分清。
CREATE TABLE subagent_steers (
    key         TEXT PRIMARY KEY,
    thread_id   TEXT NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    subagent_id TEXT NOT NULL,
    message     TEXT NOT NULL,
    refs        TEXT NOT NULL,                      -- JSON 数组：附件块里与内联图片的来源
    image_refs  TEXT NOT NULL,                      -- JSON 数组：与内联图片一一对应，来源不明的为空串
    settled     INTEGER NOT NULL DEFAULT 0 CHECK (settled IN (0, 1)), -- 撤回了，或已经告诉主人收不回来
    created_at  INTEGER NOT NULL
) WITHOUT ROWID;
CREATE INDEX subagent_steers_thread ON subagent_steers (thread_id, created_at);

-- +goose Down
DROP TABLE subagent_steers;
