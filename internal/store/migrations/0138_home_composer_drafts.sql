-- +goose Up
-- 首页还没有线程，主草稿和冲突副本单独保存，保留 0137 的线程外键与级联删除。
-- 列与线程草稿同形以共用读写逻辑，thread_id 在这里固定为首页同步键，不指向 threads。
CREATE TABLE home_composer_drafts (
    thread_id   TEXT    NOT NULL PRIMARY KEY CHECK (thread_id = 'home'),
    rev         INTEGER NOT NULL,
    text        TEXT    NOT NULL,
    state       TEXT    NOT NULL,
    device      TEXT    NOT NULL DEFAULT '',
    updated_at  INTEGER NOT NULL,
    sent_rev    INTEGER NOT NULL DEFAULT 0,
    sent_device TEXT    NOT NULL DEFAULT '',
    cleared_rev INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE home_composer_conflicts (
    thread_id  TEXT    NOT NULL CHECK (thread_id = 'home'),
    id         TEXT    NOT NULL PRIMARY KEY,
    device     TEXT    NOT NULL UNIQUE,
    text       TEXT    NOT NULL,
    state      TEXT    NOT NULL,
    base_rev   INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);

-- +goose Down
DROP TABLE home_composer_conflicts;
DROP TABLE home_composer_drafts;
