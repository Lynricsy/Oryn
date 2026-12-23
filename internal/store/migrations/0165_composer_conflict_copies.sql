-- +goose Up
-- 同一台设备连着被拒两次时，后一份不再顶掉前一份：去掉「每设备一份」的唯一约束（SQLite 只能重建表）。
-- 接着同一份写时，由保存请求点名它顶替哪一份（`replaces`）。已有的副本原样保留。
CREATE TABLE thread_composer_conflicts_new (
    thread_id  TEXT    NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    id         TEXT    NOT NULL,
    device     TEXT    NOT NULL,
    text       TEXT    NOT NULL,
    state      TEXT    NOT NULL,
    base_rev   INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (thread_id, id)
);
INSERT INTO thread_composer_conflicts_new (thread_id, id, device, text, state, base_rev, created_at)
SELECT thread_id, id, device, text, state, base_rev, created_at FROM thread_composer_conflicts;
DROP TABLE thread_composer_conflicts;
ALTER TABLE thread_composer_conflicts_new RENAME TO thread_composer_conflicts;

CREATE TABLE home_composer_conflicts_new (
    thread_id  TEXT    NOT NULL CHECK (thread_id = 'home'),
    id         TEXT    NOT NULL PRIMARY KEY,
    device     TEXT    NOT NULL,
    text       TEXT    NOT NULL,
    state      TEXT    NOT NULL,
    base_rev   INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);
INSERT INTO home_composer_conflicts_new (thread_id, id, device, text, state, base_rev, created_at)
SELECT thread_id, id, device, text, state, base_rev, created_at FROM home_composer_conflicts;
DROP TABLE home_composer_conflicts;
ALTER TABLE home_composer_conflicts_new RENAME TO home_composer_conflicts;

-- +goose Down
-- 退回每设备一份：每台设备留最新的一份。
CREATE TABLE thread_composer_conflicts_old (
    thread_id  TEXT    NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    id         TEXT    NOT NULL,
    device     TEXT    NOT NULL,
    text       TEXT    NOT NULL,
    state      TEXT    NOT NULL,
    base_rev   INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (thread_id, id),
    UNIQUE (thread_id, device)
);
INSERT OR REPLACE INTO thread_composer_conflicts_old (thread_id, id, device, text, state, base_rev, created_at)
SELECT thread_id, id, device, text, state, base_rev, created_at FROM thread_composer_conflicts ORDER BY created_at, id;
DROP TABLE thread_composer_conflicts;
ALTER TABLE thread_composer_conflicts_old RENAME TO thread_composer_conflicts;

CREATE TABLE home_composer_conflicts_old (
    thread_id  TEXT    NOT NULL CHECK (thread_id = 'home'),
    id         TEXT    NOT NULL PRIMARY KEY,
    device     TEXT    NOT NULL UNIQUE,
    text       TEXT    NOT NULL,
    state      TEXT    NOT NULL,
    base_rev   INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);
INSERT OR REPLACE INTO home_composer_conflicts_old (thread_id, id, device, text, state, base_rev, created_at)
SELECT thread_id, id, device, text, state, base_rev, created_at FROM home_composer_conflicts ORDER BY created_at, id;
DROP TABLE home_composer_conflicts;
ALTER TABLE home_composer_conflicts_old RENAME TO home_composer_conflicts;
