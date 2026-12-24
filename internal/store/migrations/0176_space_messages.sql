-- +goose Up
-- Space 协调者之间的消息（正文不在这里：随投递落在 thread_sends 与对方的转录里）。id 同时是投递标签。
--   要答复的（needs_reply = 1）一直留着、不设时限：只有收件方能用 id 回答，可以回答多次；
--   仅告知与答复只为知道有没有送达，得到结果就删。
-- to_thread 不设外键：对方 Space 删除时先告诉发件方，再由代码删行。
CREATE TABLE space_messages (
    id          TEXT    PRIMARY KEY,                -- spm_<ULID>
    from_thread TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,  -- 发件方的协调对话
    to_thread   TEXT    NOT NULL,                   -- 收件方的协调对话
    needs_reply INTEGER NOT NULL,
    created_at  INTEGER NOT NULL,
    settled_at  INTEGER,                            -- 收件方处理它的那个回合有了结局（或确认不了送达）
    answered_at INTEGER,                            -- 第一次答复
    closed_at   INTEGER                             -- 收件方 Space 归档，已告诉发件方不会再有答复
);
CREATE INDEX space_messages_to ON space_messages (to_thread);
CREATE INDEX space_messages_from ON space_messages (from_thread);

-- 等着投给协调对话的状态通知（已读未答、出错、不会再有答复……）。交给 threads 落库后删行；对方暂时收不了时留着重试。
CREATE TABLE space_notices (
    id         TEXT    PRIMARY KEY,                 -- spn_<ULID>
    thread_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    text       TEXT    NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX space_notices_thread ON space_notices (thread_id);

-- +goose Down
DROP TABLE space_notices;
DROP TABLE space_messages;
