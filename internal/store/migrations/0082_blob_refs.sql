-- +goose Up
-- 会话图片 blob 的持久引用（C7）：转录条目里的 `blob:sha256:<hex>` 按线程登记，线程删除时经外键级联一并删除。
-- 不再被任何线程引用的 blob 记下 unref_at，超过宽限期后由线程服务分批删除文件与行（threads/blobgc.go）。
-- 已有 blob 的引用由启动回填从现有条目解析（blob_gc_state 记回填游标）；回填完成之前不删除任何 blob。
CREATE TABLE blob_refs (
    sha256    TEXT NOT NULL,
    thread_id TEXT NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    PRIMARY KEY (sha256, thread_id)
) WITHOUT ROWID;
CREATE INDEX blob_refs_thread ON blob_refs (thread_id);

ALTER TABLE blobs ADD COLUMN unref_at INTEGER;
CREATE INDEX blobs_unref_at ON blobs (unref_at) WHERE unref_at IS NOT NULL;

-- 引用的增减由触发器维护 unref_at，不依赖调用方记得：线程删除经外键级联删掉引用（级联同样触发触发器），最后一条引用
-- 消失时记下时刻；重新被引用时清掉；登记时就没有引用的 blob（如按需补拉）从登记起计时。时间为 UTC 毫秒。
-- +goose StatementBegin
CREATE TRIGGER blob_refs_unref AFTER DELETE ON blob_refs
WHEN NOT EXISTS (SELECT 1 FROM blob_refs WHERE sha256 = OLD.sha256)
BEGIN
    UPDATE blobs SET unref_at = CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER)
    WHERE sha256 = OLD.sha256 AND unref_at IS NULL;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER blob_refs_ref AFTER INSERT ON blob_refs
BEGIN
    UPDATE blobs SET unref_at = NULL WHERE sha256 = NEW.sha256 AND unref_at IS NOT NULL;
END;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TRIGGER blobs_unref_on_insert AFTER INSERT ON blobs
WHEN NOT EXISTS (SELECT 1 FROM blob_refs WHERE sha256 = NEW.sha256)
BEGIN
    UPDATE blobs SET unref_at = CAST((julianday('now') - 2440587.5) * 86400000 AS INTEGER) WHERE sha256 = NEW.sha256;
END;
-- +goose StatementEnd

-- 单行：回填游标（entries 主键 (thread_id, seq)）与是否完成。
CREATE TABLE blob_gc_state (
    id              INTEGER PRIMARY KEY CHECK (id = 1),
    backfill_thread TEXT    NOT NULL DEFAULT '',
    backfill_seq    INTEGER NOT NULL DEFAULT 0,
    backfill_done   BOOLEAN NOT NULL DEFAULT 0
);
INSERT INTO blob_gc_state (id) VALUES (1);

-- +goose Down
DROP TABLE blob_gc_state;
DROP TRIGGER blobs_unref_on_insert;
DROP TRIGGER blob_refs_ref;
DROP TRIGGER blob_refs_unref;
DROP INDEX blobs_unref_at;
ALTER TABLE blobs DROP COLUMN unref_at;
DROP INDEX blob_refs_thread;
DROP TABLE blob_refs;
