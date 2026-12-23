-- +goose Up
-- 用户消息的幂等键。控制面重启后内存里的键没了，网页会用同一个键重发还没等到应答的消息，据此判断：
--   键已在这里 = 同一条的重发，不是另一台设备又发了一次；
--   proc = 写给了哪个 agent 进程，写出之前记下（空 = 从没写出过）。同一个进程会按键去重，换了进程就无从确认、不再自动发。
-- 与输入框草稿的认领（sent_rev）同一事务写入，rev 是认领的版本（没有认领为 0）。只留最近一天。
CREATE TABLE thread_sends (
    thread_id  TEXT    NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    key        TEXT    NOT NULL,
    rev        INTEGER NOT NULL,
    proc       TEXT    NOT NULL DEFAULT '',
    written_at INTEGER NOT NULL DEFAULT 0, -- 第一次写给 proc 的时刻
    created_at INTEGER NOT NULL,
    PRIMARY KEY (thread_id, key)
);

-- +goose Down
DROP TABLE thread_sends;
