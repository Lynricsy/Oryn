-- +goose Up
-- 工作线程回话：协调对话（全局助手、Bot、Space 协调者）经 send_message / create_thread 给工作线程发过消息后，
-- 该线程在 granted_at 起的一段时间内可以用 thread.send 给它补发消息（之外的协调对话仍不可联系）。
-- 每对（线程, 协调对话）一行，再次发消息时刷新 granted_at；过期的行每天裁剪。
CREATE TABLE thread_reply_grants (
    thread_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    reply_to   TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    granted_at INTEGER NOT NULL,
    PRIMARY KEY (thread_id, reply_to)
);
CREATE INDEX thread_reply_grants_reply_to ON thread_reply_grants (reply_to);
CREATE INDEX thread_reply_grants_granted_at ON thread_reply_grants (granted_at);

-- +goose Down
DROP INDEX thread_reply_grants_granted_at;
DROP INDEX thread_reply_grants_reply_to;
DROP TABLE thread_reply_grants;
