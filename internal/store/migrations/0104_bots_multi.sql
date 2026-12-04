-- +goose Up
-- M44：专职 Bot。主人可以有多个 Bot：每个 Bot 一条主线、一份备忘、自己的电脑绑定；自动来料（定时、GitHub 触发规则、
-- 收件）可以交给指定的 Bot；守门人加账号总上限。所有新加的 bot_id 列为 NULL 时都表示主 Bot（is_primary = 1）。

-- ---------- bots ----------
-- created_by：owner（主人建的，含迁移出来的主 Bot）或 bot:<id>（由那个 Bot 的工具建的）。
-- main_notes / main_notes_updated_at：这个 Bot 主线的备忘（上限 1500 字，由服务层校验），从 assistant_settings 搬来。
-- computer_binding：shared（共享的助手电脑）、none（不用电脑）或 orb id（独立电脑）；取值由服务层校验。
-- short_id：技能前缀（b<short_id>-<名字>）与私有记忆 bank 名（oryn-bot-<short_id>）用的短 id，主 Bot 为 primary，
-- 其余为 8 位小写 base32。ADD COLUMN 加不了没有缺省值的 NOT NULL，所以列可空，由 InsertBot 保证必填，唯一性靠索引。
ALTER TABLE bots ADD COLUMN created_by TEXT NOT NULL DEFAULT 'owner' CHECK (created_by = 'owner' OR created_by LIKE 'bot:%');
ALTER TABLE bots ADD COLUMN main_notes TEXT NOT NULL DEFAULT '';
ALTER TABLE bots ADD COLUMN main_notes_updated_at INTEGER;
ALTER TABLE bots ADD COLUMN computer_binding TEXT NOT NULL DEFAULT 'shared';
ALTER TABLE bots ADD COLUMN short_id TEXT;
UPDATE bots SET short_id = 'primary' WHERE is_primary = 1;
CREATE UNIQUE INDEX bots_short_id ON bots (short_id);

-- 主线备忘搬到主 Bot。assistant_settings.main_notes* 不删（回滚安全），之后不再读写。
UPDATE bots SET
    main_notes = COALESCE((SELECT a.main_notes FROM assistant_settings a WHERE a.id = 1), ''),
    main_notes_updated_at = (SELECT a.main_notes_updated_at FROM assistant_settings a WHERE a.id = 1)
WHERE is_primary = 1;

-- ---------- threads ----------
-- bot_id：助手对话（kind = assistant，含主线）所属的 Bot，其它种类为 NULL。现有主线与全部助手对话回填为主 Bot；
-- 没有主 Bot 行时不回填（保持 NULL，读取方按主 Bot 处理）。
-- 主线唯一性改为每个 Bot 至多一条。部分唯一索引不对 NULL 去重，所以先回填再建索引。
ALTER TABLE threads ADD COLUMN bot_id TEXT REFERENCES bots (id);
UPDATE threads SET bot_id = (SELECT b.id FROM bots b WHERE b.is_primary = 1)
WHERE (main = 1 OR kind = 'assistant') AND EXISTS (SELECT 1 FROM bots b WHERE b.is_primary = 1);
DROP INDEX threads_main;
CREATE UNIQUE INDEX threads_main ON threads (bot_id) WHERE main = 1;

-- ---------- 自动来料 ----------
-- 收件与 GitHub 触发规则交给哪个 Bot 的主线；NULL = 主 Bot（hand_to_assistant 的含义变为「交给 bot_id 那条主线」）。
ALTER TABLE assistant_inbox ADD COLUMN bot_id TEXT;
ALTER TABLE github_triggers ADD COLUMN bot_id TEXT;

-- ---------- schedules ----------
-- 加 bot_id（NULL = 主 Bot；不回填，现有定时都归主 Bot），paused_reason 增加 bot_archived（所属 Bot 归档时暂停，取消归档
-- 时恢复）。SQLite 改不了 CHECK，照 0066 重建：外键子链（schedule_runs、schedule_webhooks → schedules）先搬进无约束暂存表，
-- 由子到父删除、由父到子重建，再搬回，避免 CASCADE 误删数据。原有列顺序不变，bot_id 追加在末尾。
CREATE TABLE schedule_runs_keep (
    id TEXT, schedule_id TEXT, thread_id TEXT, trigger TEXT, scheduled_for INTEGER, missed INTEGER, started_at INTEGER,
    delivered_at INTEGER, finished_at INTEGER, status TEXT, error TEXT, payload TEXT
);
INSERT INTO schedule_runs_keep (id, schedule_id, thread_id, trigger, scheduled_for, missed, started_at, delivered_at,
                                finished_at, status, error, payload)
SELECT id, schedule_id, thread_id, trigger, scheduled_for, missed, started_at, delivered_at, finished_at, status, error,
       payload
FROM schedule_runs;

CREATE TABLE schedule_webhooks_keep (
    schedule_id TEXT, key_hash TEXT, secret_enc BLOB, created_at INTEGER, rotated_at INTEGER, last_called_at INTEGER
);
INSERT INTO schedule_webhooks_keep (schedule_id, key_hash, secret_enc, created_at, rotated_at, last_called_at)
SELECT schedule_id, key_hash, secret_enc, created_at, rotated_at, last_called_at FROM schedule_webhooks;

CREATE TABLE schedules_keep (
    id TEXT, mode TEXT, thread_id TEXT, project_id TEXT, space_id TEXT, name TEXT, kind TEXT, spec TEXT, timezone TEXT,
    run_at INTEGER, ends_at INTEGER, prompt TEXT, enabled BOOLEAN, paused_reason TEXT, next_run_at INTEGER,
    last_run_at INTEGER, run_count INTEGER, failures INTEGER, created_by TEXT, created_at INTEGER, updated_at INTEGER,
    model TEXT, thinking_level TEXT, provider TEXT, orb_type TEXT, overlap TEXT, keep_last INTEGER, rev INTEGER,
    hand_to_assistant INTEGER, role TEXT, gate_host TEXT, gate_command TEXT, gate_timeout INTEGER
);
INSERT INTO schedules_keep (id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt,
                            enabled, paused_reason, next_run_at, last_run_at, run_count, failures, created_by, created_at,
                            updated_at, model, thinking_level, provider, orb_type, overlap, keep_last, rev,
                            hand_to_assistant, role, gate_host, gate_command, gate_timeout)
SELECT id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt, enabled,
       paused_reason, next_run_at, last_run_at, run_count, failures, created_by, created_at, updated_at, model,
       thinking_level, provider, orb_type, overlap, keep_last, rev, hand_to_assistant, role, gate_host, gate_command,
       gate_timeout
FROM schedules;

DROP TABLE schedule_webhooks;
DROP INDEX schedule_runs_open;
DROP INDEX schedule_runs_schedule;
DROP TABLE schedule_runs;
DROP INDEX schedules_due;
DROP INDEX schedules_project;
DROP INDEX schedules_thread;
DROP TABLE schedules;

CREATE TABLE schedules (
    id                TEXT    PRIMARY KEY,
    mode              TEXT    NOT NULL CHECK (mode IN ('thread', 'new_thread')),
    thread_id         TEXT    REFERENCES threads (id) ON DELETE CASCADE,
    project_id        TEXT    REFERENCES projects (id) ON DELETE CASCADE,
    space_id          TEXT,
    name              TEXT    NOT NULL DEFAULT '',
    kind              TEXT    NOT NULL CHECK (kind IN ('cron', 'every', 'once', 'manual')),
    spec              TEXT    NOT NULL DEFAULT '',
    timezone          TEXT    NOT NULL,
    run_at            INTEGER,
    ends_at           INTEGER,
    prompt            TEXT    NOT NULL,
    enabled           BOOLEAN NOT NULL DEFAULT 1,
    paused_reason     TEXT    CHECK (paused_reason IN ('user', 'failures', 'archived', 'done', 'bot_archived')),
    next_run_at       INTEGER,
    last_run_at       INTEGER,
    run_count         INTEGER NOT NULL DEFAULT 0,
    failures          INTEGER NOT NULL DEFAULT 0,
    created_by        TEXT    NOT NULL CHECK (created_by IN ('user', 'agent')),
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL,
    model             TEXT,
    thinking_level    TEXT,
    provider          TEXT,
    orb_type          TEXT,
    overlap           TEXT    NOT NULL DEFAULT 'skip' CHECK (overlap IN ('skip', 'allow')),
    keep_last         INTEGER NOT NULL DEFAULT 5,
    rev               INTEGER NOT NULL DEFAULT 1,
    hand_to_assistant INTEGER NOT NULL DEFAULT 0,
    role              TEXT,
    gate_host         TEXT,
    gate_command      TEXT,
    gate_timeout      INTEGER,
    bot_id            TEXT,                             -- 归属的 Bot（交给它的主线、随它归档暂停）；NULL = 主 Bot
    CHECK ((mode = 'thread') = (thread_id IS NOT NULL)),
    CHECK (mode = 'new_thread' OR (project_id IS NULL AND space_id IS NULL)),
    CHECK (kind <> 'manual' OR mode = 'new_thread')
);
INSERT INTO schedules (id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt,
                       enabled, paused_reason, next_run_at, last_run_at, run_count, failures, created_by, created_at,
                       updated_at, model, thinking_level, provider, orb_type, overlap, keep_last, rev,
                       hand_to_assistant, role, gate_host, gate_command, gate_timeout)
SELECT id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt, enabled,
       paused_reason, next_run_at, last_run_at, run_count, failures, created_by, created_at, updated_at, model,
       thinking_level, provider, orb_type, overlap, keep_last, rev, hand_to_assistant, role, gate_host, gate_command,
       gate_timeout
FROM schedules_keep;
CREATE INDEX schedules_thread ON schedules (thread_id) WHERE thread_id IS NOT NULL;
CREATE INDEX schedules_project ON schedules (project_id) WHERE mode = 'new_thread';
CREATE INDEX schedules_due ON schedules (next_run_at) WHERE enabled = 1 AND next_run_at IS NOT NULL;
CREATE INDEX schedules_bot ON schedules (bot_id) WHERE bot_id IS NOT NULL;

CREATE TABLE schedule_runs (
    id            TEXT    PRIMARY KEY,
    schedule_id   TEXT    NOT NULL REFERENCES schedules (id) ON DELETE CASCADE,
    thread_id     TEXT,
    trigger       TEXT    NOT NULL CHECK (trigger IN ('schedule', 'catchup', 'manual', 'webhook')),
    scheduled_for INTEGER NOT NULL,
    missed        INTEGER NOT NULL DEFAULT 0,
    started_at    INTEGER NOT NULL,
    delivered_at  INTEGER,
    finished_at   INTEGER,
    status        TEXT    NOT NULL CHECK (status IN ('pending', 'running', 'needs_input', 'completed', 'failed', 'skipped')),
    error         TEXT,
    payload       TEXT                                -- trigger = webhook：收到的请求（JSON），其余为 NULL
);
INSERT INTO schedule_runs SELECT * FROM schedule_runs_keep;
CREATE INDEX schedule_runs_schedule ON schedule_runs (schedule_id, started_at DESC);
CREATE INDEX schedule_runs_open ON schedule_runs (schedule_id) WHERE status IN ('pending', 'running', 'needs_input');

CREATE TABLE schedule_webhooks (
    schedule_id    TEXT    PRIMARY KEY REFERENCES schedules (id) ON DELETE CASCADE,
    key_hash       TEXT    NOT NULL UNIQUE,            -- 地址里密钥的 SHA-256（十六进制）
    secret_enc     BLOB,                               -- 密钥盒封存的签名密钥；NULL = 不要求签名
    created_at     INTEGER NOT NULL,
    rotated_at     INTEGER NOT NULL,                   -- 最近一次生成地址密钥的时刻
    last_called_at INTEGER                             -- 最近一次通过校验的调用
);
INSERT INTO schedule_webhooks SELECT * FROM schedule_webhooks_keep;

DROP TABLE schedule_webhooks_keep;
DROP TABLE schedule_runs_keep;
DROP TABLE schedules_keep;

-- ---------- 助手的电脑 ----------
-- computer_bot_id：NULL = 共享的助手电脑（computer_binding = shared 的 Bot 共用），否则是那个 Bot 的独立电脑。
-- 原先「全库至多一台」只由服务层在建 orb 的事务里复核；现在用两条部分唯一索引兜底：共享电脑至多一台、每个 Bot 至多一台
-- 独立电脑。只统计活着的：删除中、已删除（软删除留行）与失败的不算——服务层允许旧电脑删除中时建新的，旧的删除失败会转
-- failed，算进去会让这次状态转换撞索引。
ALTER TABLE orbs ADD COLUMN computer_bot_id TEXT REFERENCES bots (id);
CREATE UNIQUE INDEX orbs_computer_shared ON orbs (computer)
WHERE computer = 1 AND computer_bot_id IS NULL AND state NOT IN ('deleting', 'deleted', 'failed');
CREATE UNIQUE INDEX orbs_computer_bot ON orbs (computer_bot_id)
WHERE computer = 1 AND computer_bot_id IS NOT NULL AND state NOT IN ('deleting', 'deleted', 'failed');

-- ---------- 守门人 ----------
-- 账号总上限（全部 Bot 合计）：每小时对外消息条数、每天新收件人数；每个 Bot 仍各自按 quota_hourly 等计数。
ALTER TABLE gate_settings ADD COLUMN quota_total_hourly INTEGER NOT NULL DEFAULT 300 CHECK (quota_total_hourly > 0);
ALTER TABLE gate_settings ADD COLUMN quota_total_new_recipients_daily INTEGER NOT NULL DEFAULT 100
    CHECK (quota_total_new_recipients_daily > 0);

-- ---------- 搜索 ----------
-- 主线条目是否按「说话是工具调用」的口径（spoken）改为取线程所属 Bot 的 speech_since：bot_id 为 NULL 的旧主线按主 Bot。
-- 其余口径与 0095 相同。search_main_messages_ai 与 entries 的入索引触发器在执行时才解析视图，不必重建；已入索引的
-- 内容口径未变（此前只有主 Bot 的主线），不重建索引。
DROP VIEW search_source;
CREATE VIEW search_source AS
SELECT thread_id, seq, entry_id, ts, role, body FROM (
    SELECT thread_id, seq, entry_id, ts, role,
           CASE WHEN NOT (role = 'assistant' AND spoken)
               THEN text_body
               WHEN entry_id IN (SELECT m.anchor_entry_id FROM main_messages m
                                 WHERE m.thread_id = x.thread_id AND m.source = 'fallback')
               THEN (SELECT m.text FROM main_messages m
                     WHERE m.thread_id = x.thread_id AND m.source = 'fallback' AND m.anchor_entry_id = x.entry_id)
               -- content 为字符串时没有工具调用：草稿，body 为空（不进索引）
               WHEN json_type(p, '$.message.content') = 'array'
               THEN (SELECT group_concat(m.text, char(10))
                     FROM json_each(p, '$.message.content') c
                     JOIN main_messages m ON m.thread_id = x.thread_id AND m.source = 'tool'
                                          AND m.tool_call_id = json_extract(c.value, '$.id')
                     WHERE json_extract(c.value, '$.type') = 'toolCall' AND json_extract(c.value, '$.name') = 'tell_owner')
           END AS body
    FROM (
        SELECT thread_id, seq, entry_id, ts, p, spoken,
               json_extract(p, '$.message.role') AS role,
               CASE json_type(p, '$.message.content')
                   WHEN 'text' THEN json_extract(p, '$.message.content')
                   WHEN 'array' THEN (
                       SELECT group_concat(json_extract(c.value, '$.text'), char(10))
                       FROM json_each(p, '$.message.content') c
                       WHERE json_extract(c.value, '$.type') = 'text' AND json_type(c.value, '$.text') = 'text')
               END AS text_body
        FROM (
            SELECT e.thread_id, e.seq, e.entry_id, COALESCE(e.ts, 0) AS ts,
                   CASE WHEN json_valid(CAST(e.payload AS TEXT)) THEN CAST(e.payload AS TEXT) ELSE '{}' END AS p,
                   COALESCE(t.main = 1 AND e.ts >= (SELECT b.speech_since FROM bots b
                                                    WHERE b.id = t.bot_id OR (t.bot_id IS NULL AND b.is_primary = 1)), 0) AS spoken
            FROM entries e JOIN threads t ON t.id = e.thread_id
            WHERE e.type = 'message' AND e.stale = 0 AND instr(e.file, '/') = 0
        )
    ) x
)
WHERE role IN ('user', 'assistant') AND body IS NOT NULL AND trim(body) <> '';

-- +goose Down
-- 对称还原。旧的 threads_main 是全库至多一条主线：已有专职 Bot 的主线时（两条及以上 main = 1）重建它会失败，Down 随之
-- 失败——这是有意的：先归档或删掉专职 Bot 的主线再回滚。专职 Bot 的 bots 行本身留到 0094 的 Down。

DROP VIEW search_source;
CREATE VIEW search_source AS
SELECT thread_id, seq, entry_id, ts, role, body FROM (
    SELECT thread_id, seq, entry_id, ts, role,
           CASE WHEN NOT (role = 'assistant' AND spoken)
               THEN text_body
               WHEN entry_id IN (SELECT m.anchor_entry_id FROM main_messages m
                                 WHERE m.thread_id = x.thread_id AND m.source = 'fallback')
               THEN (SELECT m.text FROM main_messages m
                     WHERE m.thread_id = x.thread_id AND m.source = 'fallback' AND m.anchor_entry_id = x.entry_id)
               -- content 为字符串时没有工具调用：草稿，body 为空（不进索引）
               WHEN json_type(p, '$.message.content') = 'array'
               THEN (SELECT group_concat(m.text, char(10))
                     FROM json_each(p, '$.message.content') c
                     JOIN main_messages m ON m.thread_id = x.thread_id AND m.source = 'tool'
                                          AND m.tool_call_id = json_extract(c.value, '$.id')
                     WHERE json_extract(c.value, '$.type') = 'toolCall' AND json_extract(c.value, '$.name') = 'tell_owner')
           END AS body
    FROM (
        SELECT thread_id, seq, entry_id, ts, p, spoken,
               json_extract(p, '$.message.role') AS role,
               CASE json_type(p, '$.message.content')
                   WHEN 'text' THEN json_extract(p, '$.message.content')
                   WHEN 'array' THEN (
                       SELECT group_concat(json_extract(c.value, '$.text'), char(10))
                       FROM json_each(p, '$.message.content') c
                       WHERE json_extract(c.value, '$.type') = 'text' AND json_type(c.value, '$.text') = 'text')
               END AS text_body
        FROM (
            SELECT e.thread_id, e.seq, e.entry_id, COALESCE(e.ts, 0) AS ts,
                   CASE WHEN json_valid(CAST(e.payload AS TEXT)) THEN CAST(e.payload AS TEXT) ELSE '{}' END AS p,
                   COALESCE(t.main = 1 AND e.ts >= (SELECT b.speech_since FROM bots b WHERE b.is_primary = 1), 0) AS spoken
            FROM entries e JOIN threads t ON t.id = e.thread_id
            WHERE e.type = 'message' AND e.stale = 0 AND instr(e.file, '/') = 0
        )
    ) x
)
WHERE role IN ('user', 'assistant') AND body IS NOT NULL AND trim(body) <> '';

ALTER TABLE gate_settings DROP COLUMN quota_total_new_recipients_daily;
ALTER TABLE gate_settings DROP COLUMN quota_total_hourly;

DROP INDEX orbs_computer_bot;
DROP INDEX orbs_computer_shared;
ALTER TABLE orbs DROP COLUMN computer_bot_id;

-- 旧 CHECK 没有 bot_archived：因 Bot 归档而暂停的定时按「用户暂停」保留（仍停用，主人可手动恢复）。
CREATE TABLE schedule_runs_keep (
    id TEXT, schedule_id TEXT, thread_id TEXT, trigger TEXT, scheduled_for INTEGER, missed INTEGER, started_at INTEGER,
    delivered_at INTEGER, finished_at INTEGER, status TEXT, error TEXT, payload TEXT
);
INSERT INTO schedule_runs_keep SELECT * FROM schedule_runs;
CREATE TABLE schedule_webhooks_keep (
    schedule_id TEXT, key_hash TEXT, secret_enc BLOB, created_at INTEGER, rotated_at INTEGER, last_called_at INTEGER
);
INSERT INTO schedule_webhooks_keep SELECT * FROM schedule_webhooks;
CREATE TABLE schedules_keep (
    id TEXT, mode TEXT, thread_id TEXT, project_id TEXT, space_id TEXT, name TEXT, kind TEXT, spec TEXT, timezone TEXT,
    run_at INTEGER, ends_at INTEGER, prompt TEXT, enabled BOOLEAN, paused_reason TEXT, next_run_at INTEGER,
    last_run_at INTEGER, run_count INTEGER, failures INTEGER, created_by TEXT, created_at INTEGER, updated_at INTEGER,
    model TEXT, thinking_level TEXT, provider TEXT, orb_type TEXT, overlap TEXT, keep_last INTEGER, rev INTEGER,
    hand_to_assistant INTEGER, role TEXT, gate_host TEXT, gate_command TEXT, gate_timeout INTEGER
);
INSERT INTO schedules_keep (id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt,
                            enabled, paused_reason, next_run_at, last_run_at, run_count, failures, created_by, created_at,
                            updated_at, model, thinking_level, provider, orb_type, overlap, keep_last, rev,
                            hand_to_assistant, role, gate_host, gate_command, gate_timeout)
SELECT id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt, enabled,
       CASE paused_reason WHEN 'bot_archived' THEN 'user' ELSE paused_reason END, next_run_at, last_run_at, run_count,
       failures, created_by, created_at, updated_at, model, thinking_level, provider, orb_type, overlap, keep_last, rev,
       hand_to_assistant, role, gate_host, gate_command, gate_timeout
FROM schedules;

DROP TABLE schedule_webhooks;
DROP INDEX schedule_runs_open;
DROP INDEX schedule_runs_schedule;
DROP TABLE schedule_runs;
DROP INDEX schedules_bot;
DROP INDEX schedules_due;
DROP INDEX schedules_project;
DROP INDEX schedules_thread;
DROP TABLE schedules;

CREATE TABLE schedules (
    id                TEXT    PRIMARY KEY,
    mode              TEXT    NOT NULL CHECK (mode IN ('thread', 'new_thread')),
    thread_id         TEXT    REFERENCES threads (id) ON DELETE CASCADE,
    project_id        TEXT    REFERENCES projects (id) ON DELETE CASCADE,
    space_id          TEXT,
    name              TEXT    NOT NULL DEFAULT '',
    kind              TEXT    NOT NULL CHECK (kind IN ('cron', 'every', 'once', 'manual')),
    spec              TEXT    NOT NULL DEFAULT '',
    timezone          TEXT    NOT NULL,
    run_at            INTEGER,
    ends_at           INTEGER,
    prompt            TEXT    NOT NULL,
    enabled           BOOLEAN NOT NULL DEFAULT 1,
    paused_reason     TEXT    CHECK (paused_reason IN ('user', 'failures', 'archived', 'done')),
    next_run_at       INTEGER,
    last_run_at       INTEGER,
    run_count         INTEGER NOT NULL DEFAULT 0,
    failures          INTEGER NOT NULL DEFAULT 0,
    created_by        TEXT    NOT NULL CHECK (created_by IN ('user', 'agent')),
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL,
    model             TEXT,
    thinking_level    TEXT,
    provider          TEXT,
    orb_type          TEXT,
    overlap           TEXT    NOT NULL DEFAULT 'skip' CHECK (overlap IN ('skip', 'allow')),
    keep_last         INTEGER NOT NULL DEFAULT 5,
    rev               INTEGER NOT NULL DEFAULT 1,
    hand_to_assistant INTEGER NOT NULL DEFAULT 0,
    role              TEXT,
    gate_host         TEXT,
    gate_command      TEXT,
    gate_timeout      INTEGER,
    CHECK ((mode = 'thread') = (thread_id IS NOT NULL)),
    CHECK (mode = 'new_thread' OR (project_id IS NULL AND space_id IS NULL)),
    CHECK (kind <> 'manual' OR mode = 'new_thread')
);
INSERT INTO schedules SELECT * FROM schedules_keep;
CREATE INDEX schedules_thread ON schedules (thread_id) WHERE thread_id IS NOT NULL;
CREATE INDEX schedules_project ON schedules (project_id) WHERE mode = 'new_thread';
CREATE INDEX schedules_due ON schedules (next_run_at) WHERE enabled = 1 AND next_run_at IS NOT NULL;

CREATE TABLE schedule_runs (
    id            TEXT    PRIMARY KEY,
    schedule_id   TEXT    NOT NULL REFERENCES schedules (id) ON DELETE CASCADE,
    thread_id     TEXT,
    trigger       TEXT    NOT NULL CHECK (trigger IN ('schedule', 'catchup', 'manual', 'webhook')),
    scheduled_for INTEGER NOT NULL,
    missed        INTEGER NOT NULL DEFAULT 0,
    started_at    INTEGER NOT NULL,
    delivered_at  INTEGER,
    finished_at   INTEGER,
    status        TEXT    NOT NULL CHECK (status IN ('pending', 'running', 'needs_input', 'completed', 'failed', 'skipped')),
    error         TEXT,
    payload       TEXT                                -- trigger = webhook：收到的请求（JSON），其余为 NULL
);
INSERT INTO schedule_runs SELECT * FROM schedule_runs_keep;
CREATE INDEX schedule_runs_schedule ON schedule_runs (schedule_id, started_at DESC);
CREATE INDEX schedule_runs_open ON schedule_runs (schedule_id) WHERE status IN ('pending', 'running', 'needs_input');

CREATE TABLE schedule_webhooks (
    schedule_id    TEXT    PRIMARY KEY REFERENCES schedules (id) ON DELETE CASCADE,
    key_hash       TEXT    NOT NULL UNIQUE,            -- 地址里密钥的 SHA-256（十六进制）
    secret_enc     BLOB,                               -- 密钥盒封存的签名密钥；NULL = 不要求签名
    created_at     INTEGER NOT NULL,
    rotated_at     INTEGER NOT NULL,                   -- 最近一次生成地址密钥的时刻
    last_called_at INTEGER                             -- 最近一次通过校验的调用
);
INSERT INTO schedule_webhooks SELECT * FROM schedule_webhooks_keep;

DROP TABLE schedule_webhooks_keep;
DROP TABLE schedule_runs_keep;
DROP TABLE schedules_keep;

ALTER TABLE github_triggers DROP COLUMN bot_id;
ALTER TABLE assistant_inbox DROP COLUMN bot_id;

DROP INDEX threads_main;
CREATE UNIQUE INDEX threads_main ON threads (main) WHERE main = 1;
ALTER TABLE threads DROP COLUMN bot_id;

-- 主 Bot 的备忘写回 assistant_settings（旧代码从那里读）。
INSERT INTO assistant_settings (id, main_notes, main_notes_updated_at, updated_at)
SELECT 1, b.main_notes, b.main_notes_updated_at, COALESCE(b.main_notes_updated_at, b.updated_at)
FROM bots b WHERE b.is_primary = 1 AND (b.main_notes <> '' OR b.main_notes_updated_at IS NOT NULL)
ON CONFLICT (id) DO UPDATE SET main_notes = excluded.main_notes, main_notes_updated_at = excluded.main_notes_updated_at;

DROP INDEX bots_short_id;
ALTER TABLE bots DROP COLUMN short_id;
ALTER TABLE bots DROP COLUMN computer_binding;
ALTER TABLE bots DROP COLUMN main_notes_updated_at;
ALTER TABLE bots DROP COLUMN main_notes;
ALTER TABLE bots DROP COLUMN created_by;
