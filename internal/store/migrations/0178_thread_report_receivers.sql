-- +goose Up
-- 回报登记改为按（线程，接收的协调对话）各自一行：几个协调对话先后给同一条线程发消息时，后发的不再顶掉先发的，
-- 投递状态、重试与回话窗口各自独立。已有登记连同投递状态原样保留。没有别的表引用 thread_reports，直接重建。
CREATE TABLE thread_reports_new (
    thread_id    TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    report_to    TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    requested_at INTEGER NOT NULL,
    gen          TEXT    NOT NULL DEFAULT '',
    attempts     INTEGER NOT NULL DEFAULT 0,
    next_at      INTEGER,
    sent_at      INTEGER,
    PRIMARY KEY (thread_id, report_to)
);
INSERT INTO thread_reports_new (thread_id, report_to, requested_at, gen, attempts, next_at, sent_at)
SELECT thread_id, report_to, requested_at, gen, attempts, next_at, sent_at FROM thread_reports;
DROP TABLE thread_reports;
ALTER TABLE thread_reports_new RENAME TO thread_reports;
CREATE INDEX thread_reports_report_to ON thread_reports (report_to);

-- 带标签的投递写给 agent 之前记一行：控制面重启后凭标签找到会话里的那一条消息，再看它所在的回合怎么结束的。
CREATE TABLE tagged_inputs (
    thread_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    tag        TEXT    NOT NULL,      -- 投递标签（回报登记的代号、定时运行的 id …）
    anchor     INTEGER NOT NULL,      -- 写出时线程最后一条条目的 seq：消息只会出现在它之后
    sha        TEXT    NOT NULL,      -- 正文的摘要
    written_at INTEGER NOT NULL,
    failed     TEXT,                  -- 确定没有执行的原因（没写出、被拒、撤回）；NULL = 执行了或不确定
    PRIMARY KEY (thread_id, tag)
);

-- 自动投递的另一方：派发消息的协调对话，或回报说的是哪条线程。控制面重启后续投前按它重新核对范围；空 = 不涉及。
ALTER TABLE thread_sends ADD COLUMN peer TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE thread_sends DROP COLUMN peer;
DROP TABLE tagged_inputs;
-- 旧结构每条线程只放得下一份：留最近登记的那份。
CREATE TABLE thread_reports_old (
    thread_id    TEXT    PRIMARY KEY REFERENCES threads (id) ON DELETE CASCADE,
    report_to    TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    requested_at INTEGER NOT NULL,
    gen          TEXT    NOT NULL DEFAULT '',
    attempts     INTEGER NOT NULL DEFAULT 0,
    next_at      INTEGER,
    sent_at      INTEGER
);
INSERT INTO thread_reports_old (thread_id, report_to, requested_at, gen, attempts, next_at, sent_at)
SELECT thread_id, report_to, requested_at, gen, attempts, next_at, sent_at FROM thread_reports WHERE true
ORDER BY requested_at DESC, report_to
ON CONFLICT (thread_id) DO NOTHING;
DROP TABLE thread_reports;
ALTER TABLE thread_reports_old RENAME TO thread_reports;
