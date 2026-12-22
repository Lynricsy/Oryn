-- +goose Up
-- 线程离开 Space 协调者的可访问范围之后（Space 换项目、线程移出、项目删除）的处理：
--   space_scope_notices 记下「已告诉协调对话 conv_id：线程 thread_id 不在范围内了」，每次离开只说一次；线程回到范围内、
--   再次正常送达时删除。
CREATE TABLE space_scope_notices (
    thread_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    conv_id    TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (thread_id, conv_id)
);
CREATE INDEX space_scope_notices_conv ON space_scope_notices (conv_id);

-- schedules 加 coordinator_space_id：线程内定时最后由哪个 Space 的协调者定义（主人或别的 agent 改写、主人在范围外恢复后为
-- NULL；Space 删除时置空）。paused_reason 增加 out_of_scope（目标线程离开该 Space 的范围时暂停）。SQLite 改不了 CHECK，照
-- 0106 重建：外键子表先搬进无约束暂存表，由子到父删除、由父到子重建，再搬回。原有列顺序不变，新列在末尾。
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
    hand_to_assistant INTEGER, role TEXT, gate_host TEXT, gate_command TEXT, gate_timeout INTEGER,
    bot_id TEXT, self_initiated INTEGER, show_in_thread_list INTEGER
);
INSERT INTO schedules_keep (id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt,
                            enabled, paused_reason, next_run_at, last_run_at, run_count, failures, created_by, created_at,
                            updated_at, model, thinking_level, provider, orb_type, overlap, keep_last, rev,
                            hand_to_assistant, role, gate_host, gate_command, gate_timeout, bot_id,
                            self_initiated, show_in_thread_list)
SELECT id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt, enabled,
       paused_reason, next_run_at, last_run_at, run_count, failures, created_by, created_at, updated_at, model,
       thinking_level, provider, orb_type, overlap, keep_last, rev, hand_to_assistant, role, gate_host, gate_command,
       gate_timeout, bot_id, self_initiated, show_in_thread_list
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
    paused_reason     TEXT    CHECK (paused_reason IN ('user', 'failures', 'archived', 'done', 'bot_archived', 'out_of_scope')),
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
    self_initiated    INTEGER NOT NULL DEFAULT 0 CHECK (self_initiated IN (0, 1)),
    show_in_thread_list INTEGER NOT NULL DEFAULT 0 CHECK (show_in_thread_list IN (0, 1)),
    coordinator_space_id TEXT REFERENCES spaces (id) ON DELETE SET NULL,
    CHECK ((mode = 'thread') = (thread_id IS NOT NULL)),
    CHECK (mode = 'new_thread' OR (project_id IS NULL AND space_id IS NULL)),
    CHECK (kind <> 'manual' OR mode = 'new_thread')
);
INSERT INTO schedules (id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt,
                       enabled, paused_reason, next_run_at, last_run_at, run_count, failures, created_by, created_at,
                       updated_at, model, thinking_level, provider, orb_type, overlap, keep_last, rev,
                       hand_to_assistant, role, gate_host, gate_command, gate_timeout, bot_id,
                            self_initiated, show_in_thread_list)
SELECT id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt, enabled,
       paused_reason, next_run_at, last_run_at, run_count, failures, created_by, created_at, updated_at, model,
       thinking_level, provider, orb_type, overlap, keep_last, rev, hand_to_assistant, role, gate_host, gate_command,
       gate_timeout, bot_id, self_initiated, show_in_thread_list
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
CREATE INDEX schedules_coordinator_space ON schedules (coordinator_space_id) WHERE coordinator_space_id IS NOT NULL;

-- 现有的线程内定时按操作记录回填：最后一次定义它的是某个 Space 的协调者。操作记录只留 90 天，更早的查不到、按没有归属处理。
UPDATE schedules SET coordinator_space_id = (
    SELECT sp.id FROM spaces sp WHERE sp.thread_id = (
        SELECT a.actor_thread_id FROM coord_actions a
        WHERE a.schedule_id = schedules.id AND a.action = 'set_schedule' AND a.ok = 1
          AND a.summary NOT LIKE 'pause · %' AND a.summary NOT LIKE 'resume · %'
        ORDER BY a.ts DESC, a.id DESC LIMIT 1))
WHERE mode = 'thread' AND created_by = 'agent';

-- +goose Down
-- 旧 CHECK 没有 out_of_scope：因此暂停的按「用户暂停」保留（仍停用，主人可手动恢复）。
DROP INDEX schedules_coordinator_space;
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
    hand_to_assistant INTEGER, role TEXT, gate_host TEXT, gate_command TEXT, gate_timeout INTEGER,
    bot_id TEXT, self_initiated INTEGER, show_in_thread_list INTEGER
);
INSERT INTO schedules_keep (id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt,
                            enabled, paused_reason, next_run_at, last_run_at, run_count, failures, created_by, created_at,
                            updated_at, model, thinking_level, provider, orb_type, overlap, keep_last, rev,
                            hand_to_assistant, role, gate_host, gate_command, gate_timeout, bot_id,
                            self_initiated, show_in_thread_list)
SELECT id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt, enabled,
       CASE paused_reason WHEN 'out_of_scope' THEN 'user' ELSE paused_reason END, next_run_at, last_run_at, run_count, failures, created_by, created_at, updated_at, model,
       thinking_level, provider, orb_type, overlap, keep_last, rev, hand_to_assistant, role, gate_host, gate_command,
       gate_timeout, bot_id, self_initiated, show_in_thread_list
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
    self_initiated    INTEGER NOT NULL DEFAULT 0 CHECK (self_initiated IN (0, 1)),
    show_in_thread_list INTEGER NOT NULL DEFAULT 0 CHECK (show_in_thread_list IN (0, 1)),
    CHECK ((mode = 'thread') = (thread_id IS NOT NULL)),
    CHECK (mode = 'new_thread' OR (project_id IS NULL AND space_id IS NULL)),
    CHECK (kind <> 'manual' OR mode = 'new_thread')
);
INSERT INTO schedules (id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt,
                       enabled, paused_reason, next_run_at, last_run_at, run_count, failures, created_by, created_at,
                       updated_at, model, thinking_level, provider, orb_type, overlap, keep_last, rev,
                       hand_to_assistant, role, gate_host, gate_command, gate_timeout, bot_id,
                            self_initiated, show_in_thread_list)
SELECT id, mode, thread_id, project_id, space_id, name, kind, spec, timezone, run_at, ends_at, prompt, enabled,
       paused_reason, next_run_at, last_run_at, run_count, failures, created_by, created_at, updated_at, model,
       thinking_level, provider, orb_type, overlap, keep_last, rev, hand_to_assistant, role, gate_host, gate_command,
       gate_timeout, bot_id, self_initiated, show_in_thread_list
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

DROP INDEX space_scope_notices_conv;
DROP TABLE space_scope_notices;
