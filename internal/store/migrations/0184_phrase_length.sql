-- 常用语不再限 120 字（0109 的 CHECK）：SQLite 改不了约束，重建表。

-- +goose Up
CREATE TABLE composer_phrases_new (
    id         TEXT    PRIMARY KEY,                       -- phr_<ULID>
    text       TEXT    NOT NULL CHECK (length(text) >= 1),
    key        TEXT    NOT NULL UNIQUE CHECK (length(key) >= 1),
    position   INTEGER NOT NULL CHECK (position >= 0),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
INSERT INTO composer_phrases_new SELECT id, text, key, position, created_at, updated_at FROM composer_phrases;
DROP TABLE composer_phrases;
ALTER TABLE composer_phrases_new RENAME TO composer_phrases;
CREATE INDEX composer_phrases_position ON composer_phrases (position, id);

-- +goose Down
DELETE FROM composer_phrases WHERE length(text) > 120;
CREATE TABLE composer_phrases_old (
    id         TEXT    PRIMARY KEY,
    text       TEXT    NOT NULL CHECK (length(text) BETWEEN 1 AND 120),
    key        TEXT    NOT NULL UNIQUE CHECK (length(key) >= 1),
    position   INTEGER NOT NULL CHECK (position >= 0),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
INSERT INTO composer_phrases_old SELECT id, text, key, position, created_at, updated_at FROM composer_phrases;
DROP TABLE composer_phrases;
ALTER TABLE composer_phrases_old RENAME TO composer_phrases;
CREATE INDEX composer_phrases_position ON composer_phrases (position, id);
