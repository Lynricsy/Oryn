-- +goose Up
-- 发给 Space 协调对话的消息：别的 Space 的协调者发来的（request = 要答复，message = 仅告知或答复），以及控制面自己写的状态通知
-- （status，from_thread 为空）。对方在回合里时留在这里，静止之后按 id 顺序一条一条投；id 同时是投递标签。
--   request 一直留着、不设时限：只有收件方能用 id 回答，可以回答多次；其余有了结果就删。
-- 两端都不设外键，由代码处理：收件方 Space 删除时先告诉发件方再删行；发件方 Space 删除时只删它的请求，已受理的答复与告知照常送达
-- （正文里带着来源的快照）。
CREATE TABLE space_messages (
    id          TEXT    PRIMARY KEY,                -- spm_<ULID>
    kind        TEXT    NOT NULL CHECK (kind IN ('request', 'message', 'status')),
    from_thread TEXT,                               -- 发件方的协调对话，可能已经删除
    to_thread   TEXT    NOT NULL,                   -- 收件方的协调对话
    text        TEXT    NOT NULL,                   -- 投递的全文（已脱敏）；结算后清空
    created_at  INTEGER NOT NULL,
    sent_at     INTEGER,                            -- 交给发送队列的时间；为空 = 还在等对方静止
    settled_at  INTEGER,                            -- 收件方处理它的那个回合有了结局（或确认不了送达）
    answered_at INTEGER,                            -- 第一次答复
    closed_at   INTEGER                             -- 收件方 Space 归档，已告诉发件方不会再有答复
);
CREATE INDEX space_messages_to ON space_messages (to_thread);
CREATE INDEX space_messages_from ON space_messages (from_thread);
CREATE INDEX space_messages_unsent ON space_messages (id) WHERE sent_at IS NULL AND settled_at IS NULL;

-- +goose Down
DROP TABLE space_messages;
