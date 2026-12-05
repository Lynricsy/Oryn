-- +goose Up
-- M49：记忆可审可撤。
-- 1. owner_memory_changes：主人记忆的改动清单（每日整理、主人或 Bot 的失效 / 遗忘、撤销）。同一次整理的各条共用 run_id。
--    可撤销的：主题新建（撤销 = 归档）、主题归档（撤销 = 恢复，恢复后活跃主题超过 12 个则拒绝）、事实失效与恢复。
--    只记录不可撤的：保留、刷新、按来源遗忘与排除（原文已删）。保留 90 天、最多 1000 行。
--    actor 是做这次改动的一方（计划里叫 by；BY 是 SQL 关键字，列名改用 actor）。
--    subject 只存显示名（主题名、来源对话标题），不存事实正文：正文副本会让「遗忘」失效。
CREATE TABLE owner_memory_changes (
    id        TEXT    PRIMARY KEY,                -- omc_<ULID>
    at        INTEGER NOT NULL,
    run_id    TEXT,
    kind      TEXT    NOT NULL CHECK (kind IN ('topic_created', 'topic_archived', 'topic_restored', 'topic_kept',
                                               'topic_refreshed', 'fact_invalidated', 'fact_restored', 'source_forgotten')),
    actor     TEXT    NOT NULL CHECK (actor IN ('daily', 'owner', 'bot', 'undo')),
    topic_id  TEXT,
    fact_id   TEXT,
    thread_id TEXT,                               -- Bot 做的改动：它的对话；source_forgotten：被遗忘的来源
    subject   TEXT,
    before    TEXT,                               -- JSON
    after     TEXT,                               -- JSON
    undoable  INTEGER NOT NULL DEFAULT 0 CHECK (undoable IN (0, 1)),
    undone_at INTEGER
);
CREATE INDEX owner_memory_changes_at ON owner_memory_changes (at);

-- 2. owner_memory_topic_versions：主题文本的本地版本（Hindsight 里的内容 orynd 改不了，撤销文本 = 固定旧版用于注入）。
--    刷新前存一版（pre_refresh），读到新哈希时补一版（observed）。每主题留 8 版、60 天（被固定的不删）。
--    任何遗忘或失效之后清空全部版本的正文（content 置 NULL、记 purged_at），同时清掉固定与注入快照。
CREATE TABLE owner_memory_topic_versions (
    id           TEXT    PRIMARY KEY,             -- omv_<ULID>
    model_id     TEXT    NOT NULL REFERENCES owner_memory_topics (model_id) ON DELETE CASCADE,
    content      TEXT,
    content_hash TEXT    NOT NULL,
    captured_at  INTEGER NOT NULL,
    source       TEXT    NOT NULL CHECK (source IN ('pre_refresh', 'observed')),
    purged_at    INTEGER
);
CREATE INDEX owner_memory_topic_versions_model ON owner_memory_topic_versions (model_id, captured_at);

ALTER TABLE owner_memory_topics ADD COLUMN pinned_version_id TEXT;

-- 3. bot_notes_versions：主线备忘被覆盖前的文本，每个 Bot 留最近 10 次。actor 是覆盖它的一方。
CREATE TABLE bot_notes_versions (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    bot_id           TEXT    NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    text             TEXT    NOT NULL,
    notes_updated_at INTEGER,                     -- 这份文本当初写入的时刻
    saved_at         INTEGER NOT NULL,            -- 被覆盖的时刻
    actor            TEXT    NOT NULL CHECK (actor IN ('owner', 'bot', 'import', 'restore')),
    thread_id        TEXT
);
CREATE INDEX bot_notes_versions_bot ON bot_notes_versions (bot_id, id);

-- +goose Down
DROP TABLE bot_notes_versions;
ALTER TABLE owner_memory_topics DROP COLUMN pinned_version_id;
DROP TABLE owner_memory_topic_versions;
DROP TABLE owner_memory_changes;
