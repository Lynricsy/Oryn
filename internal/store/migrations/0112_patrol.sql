-- +goose Up
-- M49 巡视与建议（internal/patrol）：按规则从 Bot 负责的那摊事里算出值得主人看一眼的候选，生成建议卡；不调模型。
-- bots.patrol：巡视开关，NULL = 按默认（专职 Bot 开、主 Bot 关）。
ALTER TABLE bots ADD COLUMN patrol INTEGER CHECK (patrol IN (0,1));

-- 每个 Bot 的巡视进度：上次跑完的时刻（下次 = 它 + 30 分钟）。
CREATE TABLE bot_patrol_state (
    bot_id      TEXT    PRIMARY KEY REFERENCES bots (id) ON DELETE CASCADE,
    last_run_at INTEGER
);

-- 建议：open 3 天后或条件不再成立时 expired；dismissed（不要了）保留 30 天、accepted（主人点了「开始」）与 expired 保留
-- 14 天。保留期内不再提的同键：被拒的、已开始的、满 3 天才过期的（条件消失或巡视关掉而过期的不挡）。key 由代码按 ref 生成
-- （如 pr:<repo_id>#<n>:ci:<sha>）。title / why / ask 的长度由服务端截断。
CREATE TABLE bot_suggestions (
    id             TEXT    PRIMARY KEY,                    -- bsg_<ULID>
    bot_id         TEXT    NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    key            TEXT    NOT NULL,
    kind           TEXT    NOT NULL,                       -- ci_failed | pr_ready | thread_error | thread_stuck | schedule_failed | item_stale
    title          TEXT    NOT NULL,                       -- ≤80，只由代码拼出，不含外部文本
    why            TEXT    NOT NULL,                       -- ≤400，可能含外部文本（PR 标题、作者、线程标题），已脱敏，只做展示
    ask            TEXT    NOT NULL,                       -- ≤2000，代码模板拼出，「开始」时投进 Bot 主线
    link           TEXT,
    ref_thread_id  TEXT,
    ref_project_id TEXT,
    status         TEXT    NOT NULL CHECK (status IN ('open','accepted','dismissed','expired')),
    created_at     INTEGER NOT NULL,
    resolved_at    INTEGER
);
CREATE UNIQUE INDEX bot_suggestions_open ON bot_suggestions (bot_id, key) WHERE status = 'open';
CREATE INDEX bot_suggestions_bot ON bot_suggestions (bot_id, created_at DESC);
CREATE INDEX bot_suggestions_resolved ON bot_suggestions (status, resolved_at) WHERE status <> 'open';

-- assistant_inbox：kind 增加 suggestion（主人点了建议的「开始」，投进该 Bot 主线）。SQLite 改不了 CHECK，照 0054 先搬进
-- 无约束的暂存表再重建（没有子表引用）；列顺序不变（bot_id 是 0106 追加在末尾的）。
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
    thread_id    TEXT    NOT NULL,                           -- 不设外键：线程删除后结果仍可投递
    outcome      TEXT    NOT NULL,
    body         TEXT    NOT NULL DEFAULT '',
    error        TEXT,
    created_at   INTEGER NOT NULL,
    delivered_at INTEGER,
    restricted   INTEGER NOT NULL DEFAULT 0 CHECK (restricted IN (0,1)),  -- 1 = 来自外部内容（网页、邮件、日历）
    bot_id       TEXT                                        -- 交给哪个 Bot 的主线；NULL = 主 Bot
);
CREATE INDEX assistant_inbox_pending ON assistant_inbox (created_at) WHERE delivered_at IS NULL;
INSERT INTO assistant_inbox SELECT * FROM assistant_inbox_keep;
DROP TABLE assistant_inbox_keep;

-- +goose Down
DELETE FROM assistant_inbox WHERE kind = 'suggestion';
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
    kind         TEXT    NOT NULL CHECK (kind IN ('schedule','trigger','research')),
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

DROP INDEX bot_suggestions_resolved;
DROP INDEX bot_suggestions_bot;
DROP INDEX bot_suggestions_open;
DROP TABLE bot_suggestions;
DROP TABLE bot_patrol_state;
ALTER TABLE bots DROP COLUMN patrol;
