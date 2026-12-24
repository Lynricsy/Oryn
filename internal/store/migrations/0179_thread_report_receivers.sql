-- +goose Up
-- 回报登记按（线程，代号）各一行：几个协调对话先后给同一条线程发消息时，后发的不再顶掉先发的，投递状态、重试与回话窗口各自独立；同一个
-- 协调对话在等的只有一份（thread_reports_waiting），已经在投递的不受它之后的消息影响。没有别的表引用 thread_reports，直接重建。
-- phase（internal/coord/reportphase.go）：
--   ''      等线程那个回合的终态
--   report  终态回报在投递：会话里出现它才算读到
--   check   没有证据表明回报读到了，在找证据；next_at 为空 = 会话记录还没追平
--   note    「待确认」通知在投递
--   noted   通知过了，仍在找证据
--   late    「结果未确认」的回报已读到，仍在找那个回合的终态
--   update  更正在投递
CREATE TABLE thread_reports_new (
    thread_id    TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    report_to    TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    requested_at INTEGER NOT NULL,
    gen          TEXT    NOT NULL DEFAULT '',
    attempts     INTEGER NOT NULL DEFAULT 0,
    next_at      INTEGER,
    sent_at      INTEGER,
    phase        TEXT    NOT NULL DEFAULT '' CHECK (phase IN ('', 'report', 'check', 'note', 'noted', 'late', 'update')),
    unconfirmed  INTEGER NOT NULL DEFAULT 0, -- 投出的回报说的是「结果未确认」
    note_key     TEXT    NOT NULL DEFAULT '', -- 提到它的那条「待确认」通知的键（几份可以合在一条里）
    reported_at  INTEGER,                     -- 回报投出的时刻
    PRIMARY KEY (thread_id, gen)
);
INSERT INTO thread_reports_new (thread_id, report_to, requested_at, gen, attempts, next_at, sent_at, phase, reported_at)
SELECT thread_id, report_to, requested_at, gen, attempts, next_at, sent_at,
    CASE WHEN next_at IS NULL AND sent_at IS NULL THEN '' ELSE 'report' END, sent_at FROM thread_reports;
DROP TABLE thread_reports;
ALTER TABLE thread_reports_new RENAME TO thread_reports;
CREATE UNIQUE INDEX thread_reports_waiting ON thread_reports (thread_id, report_to) WHERE phase = '';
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

-- 没有送达（state = returned）又没有证据表明确定没有执行：不自动重投，继续找证据。
ALTER TABLE thread_sends ADD COLUMN unsure INTEGER NOT NULL DEFAULT 0;

-- 自动投递的另一方：派发消息的协调对话，或回报说的是哪条线程。控制面重启后续投前按它重新核对范围；空 = 不涉及。
ALTER TABLE thread_sends ADD COLUMN peer TEXT NOT NULL DEFAULT '';

-- 升级前写出的派发：发送队列里记着标签、写出位置与正文摘要，照样能凭标签认出来。
INSERT INTO tagged_inputs (thread_id, tag, anchor, sha, written_at)
SELECT thread_id, tag, anchor, sha, written_at FROM thread_sends WHERE tag <> '' AND written_at > 0 AND sha <> ''
ON CONFLICT (thread_id, tag) DO NOTHING;

-- 升级前排着的派发没有记派发者：登记还在的按登记，已被顶掉的取控制面写在正文头行里的协调对话 id（最靠前的一个）。
UPDATE thread_sends SET peer = COALESCE(
    (SELECT r.report_to FROM thread_reports AS r WHERE r.thread_id = thread_sends.thread_id AND r.gen = thread_sends.tag),
    (SELECT t.id FROM threads AS t WHERE t.kind IN ('space', 'assistant') AND instr(CAST(thread_sends.frame AS TEXT), '(' || t.id || ') ') > 0
     ORDER BY instr(CAST(thread_sends.frame AS TEXT), '(' || t.id || ') ') LIMIT 1), '')
WHERE frame IS NOT NULL AND substr(tag, 1, 4) = 'rep_';

-- 升级前已经投出、没等到应答的回报没有留下投递记录：按不确定处理，不重投。
INSERT INTO thread_sends (thread_id, key, rev, created_at, state, origin, peer, unsure)
SELECT report_to, gen, 0, sent_at, 'returned', 1, thread_id, 1 FROM thread_reports WHERE sent_at IS NOT NULL AND gen <> ''
ON CONFLICT (thread_id, key) DO NOTHING;

-- +goose Down
ALTER TABLE thread_sends DROP COLUMN peer;
ALTER TABLE thread_sends DROP COLUMN unsure;
DROP TABLE tagged_inputs;
-- 旧结构每条线程只放得下一份：留最近登记的那份；已经通知过「待确认」的不留。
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
SELECT thread_id, report_to, requested_at, gen, attempts, next_at, sent_at FROM thread_reports
WHERE phase IN ('', 'report')
ORDER BY requested_at DESC, report_to
ON CONFLICT (thread_id) DO NOTHING;
DROP TABLE thread_reports;
ALTER TABLE thread_reports_old RENAME TO thread_reports;
