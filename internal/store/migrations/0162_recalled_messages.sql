-- +goose Up
-- 打码之后从 agent 的排队区撤回、还没重新送达的消息（T28）：撤回与重发之间控制面退出时据此补发，消息不丢。重发被受理后即删除。
CREATE TABLE recalled_messages (
    key        TEXT PRIMARY KEY,                    -- 重发帧上的 orynKey：同一个 Core 进程里重复下发只执行一次
    thread_id  TEXT NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    queue_id   TEXT NOT NULL,                       -- Core 的队列 id，只在 proc 这个进程里有意义
    proc       TEXT NOT NULL,
    message    TEXT NOT NULL,                       -- 撤回前的正文，与 queue_id 一起认出它是不是还排着
    frame      BLOB NOT NULL,                       -- 去掉不可发送的附件之后的帧，图片带来源
    removed    INTEGER NOT NULL DEFAULT 0 CHECK (removed IN (0, 1, 2)), -- 1 = 已经确定移走了；2 = 补发的也写出去了，应答还没回来
    created_at INTEGER NOT NULL
);
CREATE INDEX recalled_messages_thread ON recalled_messages (thread_id, created_at);

-- +goose Down
DROP TABLE recalled_messages;
