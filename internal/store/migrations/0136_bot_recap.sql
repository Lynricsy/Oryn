-- +goose Up
-- M54 每日回顾（internal/recap）：控制面按 Bot 的开关与时间到点查库，汇成一份事实清单（素材）；有活动才投进它的主线，
-- 由主线受限的一段用 post_recap 写成结构化的回顾。按 Bot 配置，默认关闭。
-- recap_minute：本地时间的分钟数（540 = 09:00）；recap_days：位图，周一 = 1 … 周日 = 64（31 = 工作日）；
-- recap_next_at：下次到点（UTC 毫秒），关闭时 NULL。
ALTER TABLE bots ADD COLUMN recap_enabled INTEGER NOT NULL DEFAULT 0 CHECK (recap_enabled IN (0, 1));
ALTER TABLE bots ADD COLUMN recap_minute INTEGER NOT NULL DEFAULT 540 CHECK (recap_minute BETWEEN 0 AND 1439);
ALTER TABLE bots ADD COLUMN recap_days INTEGER NOT NULL DEFAULT 31 CHECK (recap_days BETWEEN 1 AND 127);
ALTER TABLE bots ADD COLUMN recap_tz TEXT NOT NULL DEFAULT 'Asia/Shanghai';
ALTER TABLE bots ADD COLUMN recap_next_at INTEGER;

-- 每次回顾一行。status：queued（已写收件、还没送达）、delivered（post_recap 已写进 main_messages）、skipped（没调模型）、
-- silent（回顾那一段结束了但没有 post_recap）、failed（没能跑完）。reason：skipped 为 no_activity | previous_queued，
-- failed 为 expired（收件超时被丢）| lost（25 小时仍是 queued）| turn_error | 错误码。refs 是素材里出现的全部引用（JSON
-- 字符串数组，post_recap 只认这些）；content 是 post_recap 的结构化内容（JSON）。保留 30 天。
CREATE TABLE bot_recap_runs (
    id              TEXT    PRIMARY KEY,                    -- brr_<ULID>
    bot_id          TEXT    NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    trigger         TEXT    NOT NULL CHECK (trigger IN ('schedule', 'manual')),
    window_start    INTEGER NOT NULL,
    window_end      INTEGER NOT NULL,
    status          TEXT    NOT NULL CHECK (status IN ('queued', 'delivered', 'skipped', 'silent', 'failed')),
    reason          TEXT    NOT NULL DEFAULT '',
    facts_bytes     INTEGER NOT NULL DEFAULT 0,
    refs            TEXT    NOT NULL DEFAULT '[]',
    content         TEXT,
    main_message_id TEXT,
    delivered_at    INTEGER,
    seen_at         INTEGER,
    created_at      INTEGER NOT NULL,
    finished_at     INTEGER
);
CREATE INDEX bot_recap_runs_bot ON bot_recap_runs (bot_id, created_at DESC);
CREATE INDEX bot_recap_runs_queued ON bot_recap_runs (created_at) WHERE status = 'queued';

-- assistant_inbox：kind 增加 recap（source_id = run id）。照 0112 先搬进无约束的暂存表再重建；列顺序不变。
CREATE TABLE assistant_inbox_keep (
    id TEXT, kind TEXT, source_id TEXT, source_name TEXT, thread_id TEXT, outcome TEXT, body TEXT, error TEXT,
    created_at INTEGER, delivered_at INTEGER, restricted INTEGER, bot_id TEXT
);
INSERT INTO assistant_inbox_keep SELECT id, kind, source_id, source_name, thread_id, outcome, body, error, created_at, delivered_at,
    restricted, bot_id FROM assistant_inbox;
DROP INDEX assistant_inbox_pending;
DROP TABLE assistant_inbox;
CREATE TABLE assistant_inbox (
    id           TEXT    PRIMARY KEY,
    kind         TEXT    NOT NULL CHECK (kind IN ('schedule','trigger','research','suggestion','recap')),
    source_id    TEXT    NOT NULL,
    source_name  TEXT    NOT NULL,
    thread_id    TEXT    NOT NULL,                           -- 不设外键：线程删除后结果仍可投递
    outcome      TEXT    NOT NULL,
    body         TEXT    NOT NULL DEFAULT '',
    error        TEXT,
    created_at   INTEGER NOT NULL,
    delivered_at INTEGER,
    restricted   INTEGER NOT NULL DEFAULT 0 CHECK (restricted IN (0,1)),  -- 1 = 只投给受限的一段
    bot_id       TEXT                                        -- 交给哪个 Bot 的主线；NULL = 主 Bot
);
CREATE INDEX assistant_inbox_pending ON assistant_inbox (created_at) WHERE delivered_at IS NULL;
INSERT INTO assistant_inbox SELECT * FROM assistant_inbox_keep;
DROP TABLE assistant_inbox_keep;

-- +goose Down
DELETE FROM assistant_inbox WHERE kind = 'recap';
CREATE TABLE assistant_inbox_keep (
    id TEXT, kind TEXT, source_id TEXT, source_name TEXT, thread_id TEXT, outcome TEXT, body TEXT, error TEXT,
    created_at INTEGER, delivered_at INTEGER, restricted INTEGER, bot_id TEXT
);
INSERT INTO assistant_inbox_keep SELECT id, kind, source_id, source_name, thread_id, outcome, body, error, created_at, delivered_at,
    restricted, bot_id FROM assistant_inbox;
DROP INDEX assistant_inbox_pending;
DROP TABLE assistant_inbox;
CREATE TABLE assistant_inbox (
    id           TEXT    PRIMARY KEY,
    kind         TEXT    NOT NULL CHECK (kind IN ('schedule','trigger','research','suggestion')),
    source_id    TEXT    NOT NULL,
    source_name  TEXT    NOT NULL,
    thread_id    TEXT    NOT NULL,
    outcome      TEXT    NOT NULL,
    body         TEXT    NOT NULL DEFAULT '',
    error        TEXT,
    created_at   INTEGER NOT NULL,
    delivered_at INTEGER,
    restricted   INTEGER NOT NULL DEFAULT 0 CHECK (restricted IN (0,1)),
    bot_id       TEXT
);
CREATE INDEX assistant_inbox_pending ON assistant_inbox (created_at) WHERE delivered_at IS NULL;
INSERT INTO assistant_inbox SELECT * FROM assistant_inbox_keep;
DROP TABLE assistant_inbox_keep;

DELETE FROM bot_suggestions WHERE kind = 'recap';
DROP INDEX bot_recap_runs_queued;
DROP INDEX bot_recap_runs_bot;
DROP TABLE bot_recap_runs;
ALTER TABLE bots DROP COLUMN recap_next_at;
ALTER TABLE bots DROP COLUMN recap_tz;
ALTER TABLE bots DROP COLUMN recap_days;
ALTER TABLE bots DROP COLUMN recap_minute;
ALTER TABLE bots DROP COLUMN recap_enabled;
