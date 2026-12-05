-- +goose Up
-- M46：群聊房间。主人把 2-6 个 Bot 拉进一个房间当面讨论；每个成员的房间回合在它自己的主线里跑，调度游标全部持久化，
-- orynd 重启后按游标续派。房间只归档不删（删除只发生在测试与运维里，子表随之级联）；引用 bots 的外键都不级联。

-- 房间。seq 是已分配的最大行号（分配与插入在同一事务里：UPDATE rooms SET seq = seq + 1 … RETURNING seq）；
-- owner_read_seq 是主人读到的行号，只增不减；trigger_* 是当前触发（一次主人发言）的状态：trigger_id 为 NULL 表示没有
-- 进行中的触发（房间归档时清空），trigger_posts / trigger_dispatches 是本触发已用的帖数与派发数。
CREATE TABLE rooms (
    id                 TEXT    PRIMARY KEY,               -- room_<ULID>
    short_id           TEXT    NOT NULL UNIQUE,           -- 8 位小写 base32，给工具参数与投递头行用
    name               TEXT    NOT NULL CHECK (length(name) BETWEEN 1 AND 72),
    topic              TEXT    CHECK (topic IS NULL OR length(topic) <= 280),
    created_by         TEXT    NOT NULL CHECK (created_by = 'owner' OR created_by LIKE 'bot:%'),
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL,
    archived_at        INTEGER,
    seq                INTEGER NOT NULL DEFAULT 0 CHECK (seq >= 0),
    owner_read_seq     INTEGER NOT NULL DEFAULT 0 CHECK (owner_read_seq >= 0),
    trigger_id         TEXT,
    trigger_posts      INTEGER NOT NULL DEFAULT 0 CHECK (trigger_posts >= 0),
    trigger_dispatches INTEGER NOT NULL DEFAULT 0 CHECK (trigger_dispatches >= 0)
);
CREATE INDEX rooms_updated ON rooms (updated_at DESC, id DESC);

-- 成员。主人隐式在场，不占行。inactive_reason：NULL = 活跃，removed = 主人或 Bot 把它移出，bot_archived = Bot 归档
-- （取消归档时恢复）。游标（都是房间行号）：
--   woken_through：唤醒过它的最后一行；woke_depth：未派发的唤醒里最小的深度（下一回合的波次 = woke_depth + 1）；
--   dispatched_through：已派发的回合覆盖到的行，woken_through > dispatched_through 即「到期」；
--   shown_through：投递文本里给它看过的最后一行；seen_through：它在房间里看到的最后一行（含自己发的帖、read_room）；
--   owed：0 = 无，1 = 欠一回合（被唤醒时正在跑本房间回合），2 = 本触发已补派过（每触发每成员至多补派一次）；
--   failed_in_a_row：本触发里连续失败的回合数（达到上限即放弃本触发）。开新触发时 owed 与 failed_in_a_row 归零。
-- running_tag / running_since：正在跑的房间回合的投递标签（rm_…）与派发时刻，没有在跑时都为 NULL。
CREATE TABLE room_members (
    room_id            TEXT    NOT NULL REFERENCES rooms (id) ON DELETE CASCADE,
    bot_id             TEXT    NOT NULL REFERENCES bots (id),
    joined_at          INTEGER NOT NULL,
    inactive_reason    TEXT    CHECK (inactive_reason IN ('removed', 'bot_archived')),
    woken_through      INTEGER NOT NULL DEFAULT 0,
    woke_depth         INTEGER NOT NULL DEFAULT 0 CHECK (woke_depth >= 0),
    dispatched_through INTEGER NOT NULL DEFAULT 0,
    shown_through      INTEGER NOT NULL DEFAULT 0,
    owed               INTEGER NOT NULL DEFAULT 0 CHECK (owed IN (0, 1, 2)),
    failed_in_a_row    INTEGER NOT NULL DEFAULT 0 CHECK (failed_in_a_row >= 0),
    running_tag        TEXT,
    running_since      INTEGER,
    seen_through       INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (room_id, bot_id),
    CHECK ((running_tag IS NULL) = (running_since IS NULL))
);
CREATE INDEX room_members_bot ON room_members (bot_id);
CREATE UNIQUE INDEX room_members_running ON room_members (running_tag) WHERE running_tag IS NOT NULL;

-- 房间行。seq 在房间内单调（(room_id, seq) 唯一）。
-- author_kind：owner（主人发言，bot_id 为 NULL）、bot（成员发帖或成员回合出的卡片帖，bot_id 必填）、system（系统行，
-- bot_id 可选：行说的是哪个 Bot，如「X 已离开」）。kind：text、card（只读卡片帖）、system（只能由 system 写）。
-- depth：深度（主人发言 0，被深度 d 的行唤醒的回合发的帖为 d + 1）；trigger_id：写入时房间的当前触发。
-- audience（JSON）：受众 everyone / named / open、点名的成员、判官的选择、模型、延迟与回退原因；判官跑完后补写。
-- card（JSON）：confirmationId、action、what、reason、state；confirmation_id 单独成列，作答后按它找到卡片帖改状态。
-- tool_call_id：say_in_room 的工具调用 id，同一成员在同一房间里重复的调用是幂等的；turn_key：发帖回合的标识
-- （房间回合为投递标签），用来数「每回合每房间至多 3 帖」。
CREATE TABLE room_messages (
    id              TEXT    PRIMARY KEY,                  -- rmsg_<ULID>
    room_id         TEXT    NOT NULL REFERENCES rooms (id) ON DELETE CASCADE,
    seq             INTEGER NOT NULL CHECK (seq > 0),
    author_kind     TEXT    NOT NULL CHECK (author_kind IN ('owner', 'bot', 'system')),
    bot_id          TEXT    REFERENCES bots (id),
    kind            TEXT    NOT NULL CHECK (kind IN ('text', 'card', 'system')),
    text            TEXT    NOT NULL DEFAULT '',
    reply_to_seq    INTEGER,
    depth           INTEGER NOT NULL DEFAULT 0 CHECK (depth >= 0),
    trigger_id      TEXT,
    audience        TEXT,
    card            TEXT,
    confirmation_id TEXT,
    tool_call_id    TEXT,
    turn_key        TEXT,
    created_at      INTEGER NOT NULL,
    UNIQUE (room_id, seq),
    CHECK (author_kind <> 'owner' OR (bot_id IS NULL AND kind = 'text')),
    CHECK (author_kind <> 'bot' OR (bot_id IS NOT NULL AND kind IN ('text', 'card'))),
    CHECK (kind <> 'system' OR author_kind = 'system'),
    CHECK ((kind = 'card') = (card IS NOT NULL)),
    CHECK (confirmation_id IS NULL OR kind = 'card'),
    CHECK (tool_call_id IS NULL OR author_kind = 'bot')
);
CREATE UNIQUE INDEX room_messages_tool ON room_messages (room_id, bot_id, tool_call_id) WHERE tool_call_id IS NOT NULL;
CREATE UNIQUE INDEX room_messages_confirmation ON room_messages (confirmation_id) WHERE confirmation_id IS NOT NULL;
CREATE INDEX room_messages_bot ON room_messages (room_id, bot_id, seq) WHERE bot_id IS NOT NULL;

-- 通知的发送者 Bot（可空、不级联）：房间通知（没有线程，link = /assistant/rooms/<id>）记首个发言的 Bot，头像按它取。
-- 线程通知不写这一列（头像按线程所属的 Bot 算）。
ALTER TABLE notifications ADD COLUMN bot_id TEXT REFERENCES bots (id);

-- +goose Down
ALTER TABLE notifications DROP COLUMN bot_id;
DROP INDEX room_messages_bot;
DROP INDEX room_messages_confirmation;
DROP INDEX room_messages_tool;
DROP TABLE room_messages;
DROP INDEX room_members_running;
DROP INDEX room_members_bot;
DROP TABLE room_members;
DROP INDEX rooms_updated;
DROP TABLE rooms;
