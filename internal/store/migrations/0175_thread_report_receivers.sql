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

-- +goose Down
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
