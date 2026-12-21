-- +goose Up
-- 工作线程回话：协调对话（全局助手、Bot、Space 协调者）经 send_message / create_thread 给工作线程发消息后，
-- 回报登记（thread_reports）还在时线程随时可以用 thread.send / `oryn thread reply` 给它补发消息；登记被消费（回报已送出
-- 或丢弃）或被别的协调对话替换时在这里记下 released_at，之后一段时间内仍可回话。
-- 每对（线程, 协调对话）一行，再次释放时取较晚的时间；过期的行每天裁剪。
CREATE TABLE thread_reply_grants (
    thread_id   TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    reply_to    TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    released_at INTEGER NOT NULL,
    PRIMARY KEY (thread_id, reply_to)
);
CREATE INDEX thread_reply_grants_reply_to ON thread_reply_grants (reply_to);
CREATE INDEX thread_reply_grants_released_at ON thread_reply_grants (released_at);

-- +goose Down
DROP INDEX thread_reply_grants_released_at;
DROP INDEX thread_reply_grants_reply_to;
DROP TABLE thread_reply_grants;
