-- +goose Up
-- 发给 Space 协调对话的消息：别的 Space 的协调者发来的（request = 要答复，message = 仅告知或答复），以及控制面自己写的状态通知
-- （status，from_thread 为空）。对方在回合里时留在这里，静止之后按 id 顺序一条一条投；id 同时是投递标签。
--   request 一直留着、不设时限：只有收件方能用 id 回答，可以回答多次；其余有了结果就删，无法确认的留到有证据。
-- 两端都不设外键，由代码处理：收件方 Space 删除时先告诉发件方再删行；发件方 Space 删除时只删它的请求，已受理的答复与告知照常送达
-- （正文里带着来源的快照），答复里另带的新请求改成仅告知。
CREATE TABLE space_messages (
    id          TEXT    PRIMARY KEY,                -- spm_<ULID>
    kind        TEXT    NOT NULL CHECK (kind IN ('request', 'message', 'status')),
    from_thread TEXT,                               -- 发件方的协调对话，可能已经删除
    to_thread   TEXT    NOT NULL,                   -- 收件方的协调对话
    reply_to    TEXT    NOT NULL DEFAULT '',        -- 它答复的那条请求；不为空的 request 是答复里又提了新请求
    text        TEXT    NOT NULL,                   -- 投递的全文（已脱敏）；结算后清空，没送到的状态通知留着
    created_at  INTEGER NOT NULL,
    sent_at     INTEGER,                            -- 交给发送队列的时间；为空 = 还在等对方静止
    settled_at  INTEGER,                            -- 收件方处理它的那个回合有了结局（或确认不了送达）
    answered_at INTEGER,                            -- 第一次答复
    attempts    INTEGER NOT NULL DEFAULT 0,         -- 确定没有执行、重投过几次
    next_at     INTEGER,                            -- 退避到什么时候再投
    unconfirmed INTEGER NOT NULL DEFAULT 0,         -- 已按没法确认（状态通知：没送到）结算，仍在找它送达的证据
    closed_at   INTEGER                             -- 收件方 Space 归档，已告诉发件方不会再有答复
);
CREATE INDEX space_messages_to ON space_messages (to_thread);
CREATE INDEX space_messages_from ON space_messages (from_thread);
CREATE INDEX space_messages_unsent ON space_messages (id) WHERE sent_at IS NULL AND settled_at IS NULL;

-- +goose Down
DROP TABLE space_messages;
