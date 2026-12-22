-- +goose Up
-- 提问卡：Space 协调者用 ask_owner 向主人提问，挂卡后立即返回，不占回合。只有主人本人带着卡片 id 提交才算回答；
-- 对话里的消息、线程回报、定时与别的 agent 的消息都不结卡。
-- 结卡与要送回协调对话的消息写在同一行：一次更新同时落下终态、答案与 message（待投递），delivered_at 为空就继续投。
CREATE TABLE owner_questions (
    id           TEXT    PRIMARY KEY,                 -- oqs_<ULID>
    thread_id    TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    question     TEXT    NOT NULL,
    options      TEXT    NOT NULL DEFAULT '[]',       -- JSON [{"label","description"?}]；空 = 填空
    multi        BOOLEAN NOT NULL DEFAULT 0,
    recommended  INTEGER,                             -- 推荐项的下标（只作提示，从不代选）
    state        TEXT    NOT NULL DEFAULT 'pending'
                 CHECK (state IN ('pending', 'answered', 'dismissed', 'withdrawn', 'expired', 'closed')),
    selected     TEXT    NOT NULL DEFAULT '[]',       -- JSON 选中项的下标
    answer       TEXT    NOT NULL DEFAULT '',         -- 主人写的文字
    reason       TEXT    NOT NULL DEFAULT '',         -- 协调者撤回的原因
    created_at   INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL,
    settled_at   INTEGER,
    message      TEXT,                                -- 送回协调对话的正文；NULL = 不需要送（待答、协调者自己撤回）
    sent_at      INTEGER,                             -- 最近一次投出的时间，等 agent 应答
    next_at      INTEGER,                             -- 投递失败后最早的重投时间
    attempts     INTEGER NOT NULL DEFAULT 0,
    delivered_at INTEGER,
    CHECK ((state = 'pending') = (settled_at IS NULL))
);
CREATE INDEX owner_questions_pending ON owner_questions (created_at) WHERE state = 'pending';
CREATE INDEX owner_questions_undelivered ON owner_questions (settled_at) WHERE message IS NOT NULL AND delivered_at IS NULL;
CREATE INDEX owner_questions_thread ON owner_questions (thread_id);

-- +goose Down
DROP INDEX owner_questions_thread;
DROP INDEX owner_questions_undelivered;
DROP INDEX owner_questions_pending;
DROP TABLE owner_questions;
