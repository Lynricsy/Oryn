-- +goose Up
-- orb 里改过的全局 omp 配置，在控制面重写之前留的底。原文与当时所用的版本都以主密钥加密，里面可能有用户手写的密钥。
CREATE TABLE config_copies (
    id          TEXT    PRIMARY KEY,                                      -- cfc_<ULID>
    path        TEXT    NOT NULL,                                         -- 相对 ~/.omp/agent
    kind        TEXT    NOT NULL,                                         -- modified | created
    outcome     TEXT    NOT NULL,                                         -- replaced | removed | archived | kept
    size        INTEGER NOT NULL,
    content_enc BLOB    NOT NULL,
    used_enc    BLOB,                                                     -- 换成的版本；没有则 NULL
    created_at  INTEGER NOT NULL,
    seen_at     INTEGER                                                   -- 主人看过提示的时间
);
-- 看得到这份留底的线程：留底时在同一台 orb 上的全部线程。环境换新之后线程不再指向原来的 orb，所以记线程而不是 orb。
CREATE TABLE config_copy_threads (
    copy_id   TEXT NOT NULL REFERENCES config_copies (id) ON DELETE CASCADE,
    thread_id TEXT NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    PRIMARY KEY (thread_id, copy_id)
) WITHOUT ROWID;
CREATE INDEX config_copy_threads_copy ON config_copy_threads (copy_id);
-- 最后一个线程删除后，留底没有人看得到了，一并删掉
-- +goose StatementBegin
CREATE TRIGGER config_copies_orphan AFTER DELETE ON config_copy_threads
WHEN NOT EXISTS (SELECT 1 FROM config_copy_threads WHERE copy_id = OLD.copy_id)
BEGIN
    DELETE FROM config_copies WHERE id = OLD.copy_id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER config_copies_orphan;
DROP TABLE config_copy_threads;
DROP TABLE config_copies;
