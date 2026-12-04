-- +goose Up
-- M37：主 Bot。全局助手成为 bots 表里 is_primary = 1 的一行；主线只经 tell_owner 说话，已发送消息单独落表；Bot 自己
-- 维护的技能按版本保存。

-- Bot：身份（名字、头衔、persona、头像）与自己设的思考档位。主线 = 主 Bot 的唯一持久对话（threads.main = 1）。
-- speech_since 是主线改为「说话是工具调用」的时刻：之前的回合按旧规则（文本即回复）显示与读取。
CREATE TABLE bots (
    id           TEXT    PRIMARY KEY,                    -- bot_<ULID>；迁移出来的主 Bot 为 bot_primary
    name         TEXT,                                   -- NULL = 缺省显示名
    title        TEXT,
    persona      TEXT    NOT NULL DEFAULT '',
    avatar_icon  TEXT,
    avatar_image TEXT,
    effort       TEXT,                                   -- NULL = 跟随「设置 → 全局助手」的思考档位
    is_primary   INTEGER NOT NULL DEFAULT 0 CHECK (is_primary IN (0, 1)),
    speech_since INTEGER NOT NULL,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    archived_at  INTEGER
);
CREATE UNIQUE INDEX bots_primary ON bots (is_primary) WHERE is_primary = 1;

-- 现有全局助手的名字与头像迁成主 Bot（没有所有者行时身份为空）；owner.assistant_* 之后不再读写。
INSERT INTO bots (id, name, avatar_icon, avatar_image, is_primary, speech_since, created_at, updated_at)
SELECT 'bot_primary', o.assistant_name, o.assistant_avatar_icon, o.assistant_avatar_image, 1,
       CAST(strftime('%s', 'now') AS INTEGER) * 1000, CAST(strftime('%s', 'now') AS INTEGER) * 1000,
       CAST(strftime('%s', 'now') AS INTEGER) * 1000
FROM (SELECT 1) LEFT JOIN owner o ON o.id = 1;

-- 主线里已发送给主人的消息：主线气泡、未读、推送、近况、主人记忆、搜索与「在新对话中继续」的唯一来源。
-- source：tool = tell_owner；fallback = 主人亲发的回合以纯文本结束时的兜底（anchor_entry_id 指向那条 assistant 条目）；
-- legacy = 切换之前的回合按旧规则回填。
CREATE TABLE main_messages (
    id              TEXT    PRIMARY KEY,                 -- mmsg_<ULID>
    thread_id       TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    bot_id          TEXT    NOT NULL REFERENCES bots (id),
    text            TEXT    NOT NULL,
    source          TEXT    NOT NULL CHECK (source IN ('tool', 'fallback', 'legacy')),
    tool_call_id    TEXT,
    anchor_entry_id TEXT,
    turn_key        TEXT,                                -- 开启回合链的 user 条目 id（尽力而为）
    created_at      INTEGER NOT NULL
);
CREATE INDEX main_messages_thread ON main_messages (thread_id, created_at, id);
CREATE UNIQUE INDEX main_messages_tool ON main_messages (thread_id, tool_call_id) WHERE source = 'tool';
CREATE UNIQUE INDEX main_messages_fallback ON main_messages (thread_id, turn_key) WHERE source = 'fallback';
CREATE UNIQUE INDEX main_messages_anchor ON main_messages (thread_id, anchor_entry_id) WHERE source = 'legacy';

-- Bot 自己写的技能，按版本保存：每个 (bot, name) 的最大 version 是现行版本，content 为空串表示已删除（墓碑）。
CREATE TABLE bot_skills (
    bot_id      TEXT    NOT NULL REFERENCES bots (id),
    name        TEXT    NOT NULL,
    version     INTEGER NOT NULL,
    description TEXT    NOT NULL DEFAULT '',
    content     TEXT    NOT NULL,
    created_by  TEXT    NOT NULL,                        -- bot（工具直接写入）、owner（确认卡批准或主人在设置里操作）
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (bot_id, name, version)
);

-- +goose Down
DROP TABLE bot_skills;
DROP INDEX main_messages_anchor;
DROP INDEX main_messages_fallback;
DROP INDEX main_messages_tool;
DROP INDEX main_messages_thread;
DROP TABLE main_messages;
DROP INDEX bots_primary;
DROP TABLE bots;
