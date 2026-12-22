-- +goose Up
-- Space 笔记，两份分开存，信任级别不同：owner_notes 由主人在网页上写，与 spaces.goal 同级；notes 由协调者用
-- update_space_notes 整体改写，可能抄录了不可信内容，只当数据用。每份各有一个从 0 开始的修订号，写入时核对。
-- 没有行 = 两份都是空的、修订号为 0。
CREATE TABLE space_notes (
    space_id         TEXT    PRIMARY KEY REFERENCES spaces (id) ON DELETE CASCADE,
    owner_notes      TEXT    NOT NULL DEFAULT '',
    owner_revision   INTEGER NOT NULL DEFAULT 0,
    owner_updated_at INTEGER,
    notes            TEXT    NOT NULL DEFAULT '',
    notes_revision   INTEGER NOT NULL DEFAULT 0,
    notes_updated_at INTEGER
);

-- +goose Down
DROP TABLE space_notes;
