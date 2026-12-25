-- +goose Up
-- orb 里才有、主人还要用的内容在控制面的留存（internal/keep）。内容一律以主密钥加密：里面可能有密钥。
-- 不到 100 KB 的密文直接放在 sealed 里，更大的放在 data_dir/kept/<id>，sealed 为 NULL。
CREATE TABLE kept_blobs (
    id     TEXT    PRIMARY KEY,                                           -- kep_<ULID>
    size   INTEGER NOT NULL,                                              -- 原文字节数
    sealed BLOB
);
-- 合计总量时只读索引，不翻带着密文的行
CREATE INDEX kept_blobs_size ON kept_blobs (size);
-- 会话附属文件：local:// 文件、大输出全文、旁问记录、改动日志。path 相对线程的会话目录。
CREATE TABLE kept_files (
    thread_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    path       TEXT    NOT NULL,
    size       INTEGER NOT NULL,
    mtime_ms   INTEGER NOT NULL,
    sha256     TEXT    NOT NULL,
    updated_at INTEGER NOT NULL,
    -- 内容读不出来（丢失或损坏）；之后又读得出来就清掉
    broken       BOOLEAN NOT NULL DEFAULT FALSE,
    -- 换新环境时没能写回：环境里没有它不等于被删掉，登记留到环境里又出现这个文件或线程删除
    not_restored BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (thread_id, path)
) WITHOUT ROWID;
-- 内容按 n 的顺序相接：追加写的文件每轮只多一段。内容相同的文件（例如分叉出来的线程）共用同一份 blob。
CREATE TABLE kept_file_parts (
    thread_id TEXT    NOT NULL,
    path      TEXT    NOT NULL,
    n         INTEGER NOT NULL,
    blob_id   TEXT    NOT NULL REFERENCES kept_blobs (id),
    PRIMARY KEY (thread_id, path, n),
    FOREIGN KEY (thread_id, path) REFERENCES kept_files (thread_id, path) ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX kept_file_parts_blob ON kept_file_parts (blob_id);
CREATE INDEX kept_files_sha ON kept_files (sha256);
-- 最近一轮的附属文件没能存好的线程；存好即删。
CREATE TABLE kept_pending (
    thread_id TEXT    PRIMARY KEY REFERENCES threads (id) ON DELETE CASCADE,
    reason    TEXT    NOT NULL,
    since     INTEGER NOT NULL
) WITHOUT ROWID;
-- +goose StatementBegin
CREATE TRIGGER kept_file_parts_orphan AFTER DELETE ON kept_file_parts
WHEN NOT EXISTS (SELECT 1 FROM kept_file_parts WHERE blob_id = OLD.blob_id)
BEGIN
    DELETE FROM kept_blobs WHERE id = OLD.blob_id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TABLE kept_pending;
DROP TRIGGER kept_file_parts_orphan;
DROP TABLE kept_file_parts;
DROP TABLE kept_files;
DROP TABLE kept_blobs;
