-- +goose Up
-- 图片版本的来源关系（T28）：打码只发生在某一个版本上，但同一张图的原图、别的标注副本里都还有没遮住的内容。这里记下每个版本从
-- 哪来，标记据此传到所有同源的未打码版本（规则见 internal/threads/lineage.go）。只增不改：登记过的来源不能被改写或撤掉。
--   scope / thread_id：同 withheld_attachments；条目 key 只在自己的 scope 内有意义，附件 id 全局唯一。
--   child / parent：附件条目 key、线程附件 id（att_…）或文件库文件 id（afl_…）。
--   kind：
--     same      同一份内容：child 是条目 key，parent 是它上传成的附件 / 文件
--     plain     child 由 parent 标注而来、没有打码：仍带着 parent 的内容
--     redacted  child 由 parent 打码而来
--     root      child 的来源已知、不是任何附件（聊天里没有 id 的图片）；parent 为空串
--   name：child 的文件名。升级前的副本没有来源记录，只能靠名字判断有没有可能同源。
CREATE TABLE attachment_lineage (
    scope      TEXT    NOT NULL,
    thread_id  TEXT    REFERENCES threads (id) ON DELETE CASCADE,
    child      TEXT    NOT NULL,
    parent     TEXT    NOT NULL,
    kind       TEXT    NOT NULL CHECK (kind IN ('same', 'plain', 'redacted', 'root')),
    name       TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (scope, child, parent, kind),
    CHECK (thread_id IS NOT NULL OR scope = 'home')
);
CREATE INDEX attachment_lineage_child ON attachment_lineage (child);
CREATE INDEX attachment_lineage_parent ON attachment_lineage (parent);
CREATE INDEX attachment_lineage_thread ON attachment_lineage (thread_id);

-- withdrawn：这次打码没有完成（撤销、放弃），标记作废、不再传给任何版本。released 而没有 withdrawn 的是主人恢复了这一个版本，
-- 同源的其他版本仍然不可发送。
ALTER TABLE withheld_attachments ADD COLUMN withdrawn INTEGER NOT NULL DEFAULT 0 CHECK (withdrawn IN (0, 1));
-- 传递标记时要看撤销过的行，索引不能只含有效的
DROP INDEX withheld_attachments_ref;
CREATE INDEX withheld_attachments_ref ON withheld_attachments (ref, released);

-- 已有草稿与冲突副本里的条目：key 与它的附件 id 是同一份内容（别的线程的附件不算）。
INSERT INTO attachment_lineage (scope, thread_id, child, parent, kind, name, created_at)
WITH drafts AS (
    SELECT thread_id AS scope, thread_id, state FROM thread_composer_drafts WHERE state <> ''
    UNION ALL SELECT thread_id, thread_id, state FROM thread_composer_conflicts WHERE state <> ''
    UNION ALL SELECT 'home', NULL, state FROM home_composer_drafts WHERE state <> ''
    UNION ALL SELECT 'home', NULL, state FROM home_composer_conflicts WHERE state <> ''
), entries AS (
    SELECT d.scope, d.thread_id, a.value AS entry, json_extract(a.value, '$.key') AS item,
        CASE WHEN json_type(a.value, '$.name') = 'text' THEN json_extract(a.value, '$.name') ELSE '' END AS name
    FROM drafts AS d, json_each(d.state, '$.attachments') AS a
    WHERE a.type = 'object' AND json_type(a.value, '$.key') = 'text'
), refs AS (
    SELECT scope, thread_id, item, name, json_extract(entry, '$.attachment.id') AS ref FROM entries
    UNION SELECT scope, thread_id, item, name, json_extract(entry, '$.libraryFile.id') FROM entries
)
SELECT r.scope, r.thread_id, r.item, r.ref, 'same', MAX(r.name), unixepoch() * 1000
FROM refs AS r
WHERE EXISTS (SELECT 1 FROM attachments AS a WHERE a.id = r.ref AND (a.thread_id IS NULL OR a.thread_id = r.scope))
   OR EXISTS (SELECT 1 FROM assistant_files AS f WHERE f.id = r.ref AND (f.thread_id IS NULL OR f.thread_id = r.scope OR f.scope = 'shared'))
GROUP BY r.scope, r.item, r.ref;

-- 旧版页面记过「打码副本替换掉了哪个条目」（supersedes，由 0156 迁成 copy:<副本 key> 的标记）：来源可靠，补成打码关系。
INSERT INTO attachment_lineage (scope, thread_id, child, parent, kind, name, created_at)
SELECT DISTINCT w.scope, w.thread_id, substr(w.mark, 6), w.ref, 'redacted', '', unixepoch() * 1000
FROM withheld_attachments AS w
WHERE w.mark GLOB 'copy:?*' AND substr(w.mark, 6) <> w.ref;

-- 文件库文件不随对话删除：对话删掉时，它的不可发送记录转到首页名下，不能因此变回可以发送。
-- +goose StatementBegin
CREATE TRIGGER withheld_library_files_detach BEFORE DELETE ON threads
BEGIN
    UPDATE OR IGNORE withheld_attachments SET scope = 'home', thread_id = NULL
    WHERE thread_id = OLD.id AND ref GLOB 'afl_*';
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER withheld_library_files_detach;
DROP INDEX withheld_attachments_ref;
CREATE INDEX withheld_attachments_ref ON withheld_attachments (ref) WHERE released = 0;
ALTER TABLE withheld_attachments DROP COLUMN withdrawn;
DROP TABLE attachment_lineage;
