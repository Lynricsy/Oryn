-- +goose Up
-- 房间白板：每个房间一份共享的 Markdown 白板（至多 4000 字），主人与成员 Bot 整体改写，记下结论、分工与待办。
-- 每次改写是一个新版本（版本号在房间内从 1 递增），room_board_versions 留每个房间最近 20 版（当前版本总在其中），
-- 主人可以把旧版本恢复为新的一版。rooms.board_version 是当前版本，0 = 从没写过；改写用它做乐观并发（带上看到的版本，
-- 不一致即冲突）。
ALTER TABLE rooms ADD COLUMN board_version INTEGER NOT NULL DEFAULT 0;

-- 成员在房间投递里看过的白板版本：白板比它新时，下一次投递带上全文。主线开新的一段（上下文清空）时归零，失败回退时也归零。
ALTER TABLE room_members ADD COLUMN board_shown INTEGER NOT NULL DEFAULT 0;

-- 白板的各个版本。author_kind：owner（主人在网页上改的或恢复的，bot_id 为 NULL）、bot（成员用 update_room_board 改的）。
-- turn_key：Bot 改写所在的回合（同 room_messages.turn_key），用来数「每回合每房间至多 3 次」。restored_from：恢复自哪一版。
CREATE TABLE room_board_versions (
    room_id       TEXT    NOT NULL REFERENCES rooms (id) ON DELETE CASCADE,
    version       INTEGER NOT NULL CHECK (version > 0),
    text          TEXT    NOT NULL,
    author_kind   TEXT    NOT NULL CHECK (author_kind IN ('owner', 'bot')),
    bot_id        TEXT    REFERENCES bots (id),
    turn_key      TEXT,
    restored_from INTEGER,
    created_at    INTEGER NOT NULL,
    PRIMARY KEY (room_id, version),
    CHECK ((author_kind = 'bot') = (bot_id IS NOT NULL)),
    CHECK (turn_key IS NULL OR author_kind = 'bot')
) WITHOUT ROWID;

-- +goose Down
DROP TABLE room_board_versions;
ALTER TABLE room_members DROP COLUMN board_shown;
ALTER TABLE rooms DROP COLUMN board_version;
