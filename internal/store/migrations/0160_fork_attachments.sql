-- +goose Up
-- fork 出来的线程带着原线程到分叉点为止的消息，也就带着这些消息里的附件（T28）。附件不复制，这里登记它能用哪几个：只有它继承的消息里
-- 列着的，分叉点之后的、还在草稿或排队里的都不算。来源关系与不可发送的标记按附件 id 记，不看这张表；反过来，有标记也不等于能用。
CREATE TABLE attachment_grants (
    thread_id     TEXT NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    attachment_id TEXT NOT NULL REFERENCES attachments (id) ON DELETE CASCADE,
    PRIMARY KEY (thread_id, attachment_id)
) WITHOUT ROWID;
CREATE INDEX attachment_grants_attachment ON attachment_grants (attachment_id);

-- image_scope：聊天图片的内容标识属于哪个线程，fork 沿用最初那个线程的 id；NULL = 自己。原线程删掉后仍不变。
ALTER TABLE threads ADD COLUMN image_scope TEXT;
CREATE INDEX threads_image_scope ON threads (image_scope) WHERE image_scope IS NOT NULL;

-- 已有的 fork：自己的用户消息里列着的、属于来源线程的附件。
CREATE TABLE fork_ancestors AS
WITH RECURSIVE up (id, ancestor, depth) AS (
    SELECT id, parent_thread_id, 1 FROM threads WHERE forked_from_entry_id IS NOT NULL AND parent_thread_id IS NOT NULL
    UNION
    SELECT up.id, t.parent_thread_id, up.depth + 1 FROM up JOIN threads AS t ON t.id = up.ancestor
    WHERE t.forked_from_entry_id IS NOT NULL AND t.parent_thread_id IS NOT NULL AND up.depth < 100
)
SELECT id, ancestor, depth FROM up;

INSERT INTO attachment_grants (thread_id, attachment_id)
SELECT DISTINCT f.id, a.id FROM fork_ancestors AS f
JOIN attachments AS a ON a.thread_id = f.ancestor
JOIN entries AS e ON e.thread_id = f.id AND e.type = 'message' AND e.stale = 0
    AND instr(CAST(e.payload AS TEXT), 'oryn-attachments') > 0
    AND instr(CAST(e.payload AS TEXT), '/' || a.id || '/') > 0
WHERE json_extract(CAST(e.payload AS TEXT), '$.message.role') = 'user';

UPDATE threads SET image_scope = (
    SELECT f.ancestor FROM fork_ancestors AS f WHERE f.id = threads.id ORDER BY f.depth DESC LIMIT 1)
WHERE id IN (SELECT id FROM fork_ancestors);
DROP TABLE fork_ancestors;

-- 原线程删掉时附件随之删除，但它 fork 出来的线程里还有同样的图：来源关系与标记留给它们，打过的码不失效（scope 不变：条目 key 仍只在
-- 原来那个输入框里有意义）。
-- +goose StatementBegin
CREATE TRIGGER fork_marks_handover BEFORE DELETE ON threads
WHEN EXISTS (SELECT 1 FROM threads AS t WHERE t.id <> OLD.id
    AND (t.image_scope = COALESCE(OLD.image_scope, OLD.id) OR t.id = OLD.image_scope))
BEGIN
    UPDATE attachment_lineage SET thread_id = (
        SELECT t.id FROM threads AS t WHERE t.id <> OLD.id
          AND (t.image_scope = COALESCE(OLD.image_scope, OLD.id) OR t.id = OLD.image_scope) ORDER BY t.id LIMIT 1)
    WHERE thread_id = OLD.id;
    UPDATE withheld_attachments SET thread_id = (
        SELECT t.id FROM threads AS t WHERE t.id <> OLD.id
          AND (t.image_scope = COALESCE(OLD.image_scope, OLD.id) OR t.id = OLD.image_scope) ORDER BY t.id LIMIT 1)
    WHERE thread_id = OLD.id;
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER fork_marks_handover;
DROP INDEX threads_image_scope;
ALTER TABLE threads DROP COLUMN image_scope;
DROP TABLE attachment_grants;
