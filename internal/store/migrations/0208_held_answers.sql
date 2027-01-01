-- +goose Up
-- 终态只保留回执。与问题绑定的密文只在等待和交付期间存在。
CREATE TABLE held_answers (
    id TEXT PRIMARY KEY,
    thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK(kind IN ('ui','question')),
    request_id TEXT NOT NULL,
    notification_id TEXT,
    key TEXT NOT NULL UNIQUE,
    state TEXT NOT NULL CHECK(state IN ('held','sending','sent','undone','failed')),
    reason TEXT,
    body_enc BLOB,
    -- 写进 agent 流前先提交；重启后没有回执也不冒险再送。
    attempted BOOLEAN NOT NULL DEFAULT 0,
    held_at INTEGER NOT NULL,
    send_at INTEGER NOT NULL,
    settled_at INTEGER,
    CHECK ((state IN ('held','sending')) = (body_enc IS NOT NULL)),
    CHECK ((state IN ('held','sending')) = (settled_at IS NULL)),
    CHECK ((state = 'failed') = (reason IS NOT NULL))
);
CREATE INDEX held_answers_thread ON held_answers(thread_id);
CREATE UNIQUE INDEX held_answers_open ON held_answers(thread_id,request_id) WHERE state IN ('held','sending');
CREATE INDEX held_answers_due ON held_answers(send_at) WHERE state='held';

-- +goose Down
DROP TABLE held_answers;
