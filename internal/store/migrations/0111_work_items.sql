-- +goose Up
-- M49 C3：事项（work items）。Bot 声明的承诺与交付物：全库编号、done_means、链接与事件流。只存 Bot 声明的 5 种状态；
-- 「等你」、没动静、线程与 PR 的状态都在读取时现算（coord/workitem_view.go）。事项不物理删除，编号由计数表发放、永不复用。

-- 编号计数器：唯一一行，NextWorkItemNumber 自增后返回（不用 MAX+1）。
CREATE TABLE work_item_counter (
    id   INTEGER PRIMARY KEY CHECK (id = 1),
    last INTEGER NOT NULL
);
INSERT INTO work_item_counter (id, last) VALUES (1, 0);

CREATE TABLE work_items (
    id                   TEXT    PRIMARY KEY,                       -- wit_<ULID>
    number               INTEGER NOT NULL UNIQUE,                   -- 全库编号，永不复用
    bot_id               TEXT    NOT NULL REFERENCES bots (id),     -- 所属 Bot（主 Bot 显式存 bot_primary）
    title                TEXT    NOT NULL,
    description          TEXT    NOT NULL DEFAULT '',
    done_means           TEXT    NOT NULL DEFAULT '',
    status               TEXT    NOT NULL CHECK (status IN ('planned', 'working', 'waiting', 'done', 'canceled')),
    wait_note            TEXT,                                      -- 只在 waiting：单行、200 字以内，写明在等什么
    close_note           TEXT,                                      -- done / canceled 的说明（取消与强制关闭的 reason）
    version              INTEGER NOT NULL DEFAULT 1,                -- 乐观并发：每次写入加一
    last_event_id        INTEGER NOT NULL DEFAULT 0,
    others_last_event_id INTEGER NOT NULL DEFAULT 0,                -- 最后一个不是主人写的事件（Web 的「未读」）
    created_by           TEXT    NOT NULL CHECK (created_by IN ('bot', 'owner')),
    origin_thread_id     TEXT,                                      -- 建它的对话；不设外键
    created_at           INTEGER NOT NULL,
    updated_at           INTEGER NOT NULL,
    last_activity_at     INTEGER NOT NULL,
    closed_at            INTEGER
);
CREATE INDEX work_items_bot ON work_items (bot_id, status, last_activity_at DESC);

-- 链接：归属由链接决定（事项不绑项目）。card 的 ref 是确认卡 id，pr 是 owner/repo#n。
CREATE TABLE work_item_links (
    item_id     TEXT    NOT NULL REFERENCES work_items (id) ON DELETE CASCADE,
    kind        TEXT    NOT NULL CHECK (kind IN ('thread', 'pr', 'url', 'file', 'todo', 'schedule', 'card')),
    ref         TEXT    NOT NULL,
    added_event INTEGER NOT NULL,
    PRIMARY KEY (item_id, kind, ref)
);
CREATE INDEX work_item_links_ref ON work_item_links (kind, ref);

-- 事件：一次写入的各条事件共用 action（该次写入的首事件 id）。主人的写入记 mail = 'owed'，由 coord 合成一条
-- 自动消息投进 Bot 主线，成功后改 sent；失败按 attempts / next_at 退避重投（照 M40 thread_reports）。
CREATE TABLE work_item_events (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    item_id         TEXT    NOT NULL REFERENCES work_items (id) ON DELETE CASCADE,
    kind            TEXT    NOT NULL CHECK (kind IN ('made', 'edited', 'status', 'commented', 'linked', 'unlinked')),
    actor_kind      TEXT    NOT NULL CHECK (actor_kind IN ('bot', 'owner', 'oryn')),
    actor_bot_id    TEXT,
    actor_thread_id TEXT,
    data            TEXT    NOT NULL DEFAULT '{}',
    mail            TEXT    CHECK (mail IN ('owed', 'sent')),
    action          INTEGER NOT NULL DEFAULT 0,
    attempts        INTEGER NOT NULL DEFAULT 0,
    next_at         INTEGER,
    created_at      INTEGER NOT NULL
);
CREATE INDEX work_item_events_item ON work_item_events (item_id, id);
CREATE INDEX work_item_events_owed ON work_item_events (action) WHERE mail = 'owed';

-- +goose Down
DROP TABLE work_item_events;
DROP TABLE work_item_links;
DROP TABLE work_items;
DROP TABLE work_item_counter;
