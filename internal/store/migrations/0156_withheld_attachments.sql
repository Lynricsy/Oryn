-- +goose Up
-- 不可发送的附件（T28）：主人给图片打码后，原图不能再交给 agent，直到主人明确恢复。与输入框草稿分开存：发送、移除附件、
-- 清空草稿、处理冲突副本都不动它。发送入口按 ref 全局查（附件 id 不复用），scope 只用来列出与授权。
--   scope：线程 id，或 'home'（首页输入框；此时 thread_id 为 NULL）。
--   ref：线程附件 id（att_…）、文件库文件 id（afl_…），或草稿里附件条目的 key（上传完成前、只内联不上传的图片没有 id）。
--   mark：一次标注的标记，各设备各次互不相同。ref 还有未撤销的标记就不可发送；恢复只撤销主人当时看得到的标记，
--     撤销过的行留着（released = 1），迟到或重放的旧标记不会让它复活。
--   rev：全表单调递增（不小于写入时刻的毫秒数，删行后也不会倒退），客户端据此丢弃迟到的旧应答。
CREATE TABLE withheld_attachments (
    scope      TEXT    NOT NULL,
    thread_id  TEXT    REFERENCES threads (id) ON DELETE CASCADE,
    ref        TEXT    NOT NULL,
    mark       TEXT    NOT NULL,
    released   INTEGER NOT NULL DEFAULT 0 CHECK (released IN (0, 1)),
    rev        INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (scope, ref, mark),
    CHECK (thread_id IS NOT NULL OR scope = 'home')
);
CREATE INDEX withheld_attachments_ref ON withheld_attachments (ref) WHERE released = 0;
CREATE INDEX withheld_attachments_thread ON withheld_attachments (thread_id);
CREATE INDEX withheld_attachments_rev ON withheld_attachments (rev);

-- 已有草稿与冲突副本 state 里的标记：条目自己的 withheld，加上打码副本 supersedes 指向的原图 key。
-- 每个标记记在 key 上；同一 scope 的任一份草稿里这个 key 对应的附件 / 库文件 id 也一并记上。
INSERT INTO withheld_attachments (scope, thread_id, ref, mark, released, rev, created_at, updated_at)
WITH drafts AS (
    SELECT thread_id AS scope, thread_id, state FROM thread_composer_drafts WHERE state <> ''
    UNION ALL SELECT thread_id, thread_id, state FROM thread_composer_conflicts WHERE state <> ''
    UNION ALL SELECT 'home', NULL, state FROM home_composer_drafts WHERE state <> ''
    UNION ALL SELECT 'home', NULL, state FROM home_composer_conflicts WHERE state <> ''
), entries AS (
    SELECT d.scope, d.thread_id, a.value AS entry, json_extract(a.value, '$.key') AS item
    FROM drafts AS d, json_each(d.state, '$.attachments') AS a
    WHERE a.type = 'object' AND json_type(a.value, '$.key') = 'text'
), marks AS (
    SELECT e.scope, e.thread_id, e.item, CAST(m.value AS TEXT) AS mark FROM entries AS e, json_each(e.entry, '$.withheld') AS m
    UNION
    SELECT e.scope, e.thread_id, CAST(m.value AS TEXT), 'copy:' || e.item FROM entries AS e, json_each(e.entry, '$.supersedes') AS m
), refs AS (
    SELECT scope, item, item AS ref FROM marks
    UNION SELECT scope, item, json_extract(entry, '$.attachment.id') FROM entries
    UNION SELECT scope, item, json_extract(entry, '$.libraryFile.id') FROM entries
)
SELECT DISTINCT m.scope, m.thread_id, r.ref, m.mark, 0, 1, unixepoch() * 1000, unixepoch() * 1000
FROM marks AS m JOIN refs AS r ON r.scope = m.scope AND r.item = m.item
WHERE r.ref IS NOT NULL AND r.ref <> '' AND m.mark <> '';

-- +goose Down
DROP TABLE withheld_attachments;
