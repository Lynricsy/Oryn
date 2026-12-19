-- +goose Up
-- M55：主动投递关口。proactive_settings 是全局一行的配额与主动偏好；proactive_prefs_versions 存偏好文字被覆盖前的版本。
CREATE TABLE proactive_settings (
    id                     INTEGER PRIMARY KEY CHECK (id = 1),
    normal_daily           INTEGER NOT NULL DEFAULT 4 CHECK (normal_daily BETWEEN 0 AND 50),
    urgent_daily           INTEGER NOT NULL DEFAULT 3 CHECK (urgent_daily BETWEEN 0 AND 50),
    followup_daily         INTEGER NOT NULL DEFAULT 1 CHECK (followup_daily BETWEEN 0 AND 10),
    preferences            TEXT    NOT NULL DEFAULT '',
    preferences_updated_at INTEGER,
    updated_at             INTEGER NOT NULL
);
CREATE TABLE proactive_prefs_versions (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    text             TEXT    NOT NULL,
    prefs_updated_at INTEGER,
    saved_at         INTEGER NOT NULL,
    actor            TEXT    NOT NULL CHECK (actor IN ('owner', 'bot')),
    bot_id           TEXT,
    thread_id        TEXT
);
-- class 是档位；bucket 非空表示这条消息占了哪一份配额；pushed_at 是交给通知服务的时刻；seen_at 是主人看到的时刻（旧消息回填为已看）。
ALTER TABLE main_messages ADD COLUMN class TEXT NOT NULL DEFAULT 'agreed' CHECK (class IN ('agreed', 'proactive'));
ALTER TABLE main_messages ADD COLUMN bucket TEXT CHECK (bucket IN ('normal', 'urgent'));
ALTER TABLE main_messages ADD COLUMN pushed_at INTEGER;
ALTER TABLE main_messages ADD COLUMN seen_at INTEGER;
UPDATE main_messages SET seen_at = created_at;
CREATE INDEX main_messages_bucket ON main_messages (pushed_at) WHERE bucket IS NOT NULL;
CREATE INDEX main_messages_unseen ON main_messages (thread_id) WHERE seen_at IS NULL;
-- 助手自己决定设的提醒（主人没有要求）。
ALTER TABLE schedules ADD COLUMN self_initiated INTEGER NOT NULL DEFAULT 0 CHECK (self_initiated IN (0, 1));
ALTER TABLE assistant_inbox ADD COLUMN proactive INTEGER NOT NULL DEFAULT 0 CHECK (proactive IN (0, 1));
ALTER TABLE research_runs ADD COLUMN followups INTEGER NOT NULL DEFAULT 0;
ALTER TABLE research_settings ADD COLUMN followup_cursor INTEGER;

-- +goose Down
ALTER TABLE research_settings DROP COLUMN followup_cursor;
ALTER TABLE research_runs DROP COLUMN followups;
ALTER TABLE assistant_inbox DROP COLUMN proactive;
ALTER TABLE schedules DROP COLUMN self_initiated;
DROP INDEX main_messages_unseen;
DROP INDEX main_messages_bucket;
ALTER TABLE main_messages DROP COLUMN seen_at;
ALTER TABLE main_messages DROP COLUMN pushed_at;
ALTER TABLE main_messages DROP COLUMN bucket;
ALTER TABLE main_messages DROP COLUMN class;
DROP TABLE proactive_prefs_versions;
DROP TABLE proactive_settings;
