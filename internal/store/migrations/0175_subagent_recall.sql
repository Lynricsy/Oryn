-- +goose Up
-- 打码之后撤回子 agent 还没读到的插话（T28）。key 就是交给 Core 的 orynMessageId：全局唯一，不复用。
-- outcome：空 = 还没问过 Core；removed = 撤回了，还没补发完；resent = 去掉不可发送的图后由 resend_key 那条替代；
-- returned = 原来的会话已经不在，放回了输入框；taken = 模型已经读到；unknown = 可能读到了，无法确认；unsupported = Core 不支持撤回；
-- discarded = 子 agent 没读到就结束了，主人丢弃了它。
ALTER TABLE subagent_steers ADD COLUMN outcome TEXT NOT NULL DEFAULT '';
ALTER TABLE subagent_steers ADD COLUMN image_refs TEXT NOT NULL DEFAULT '[]'; -- 内联图片依次的来源
ALTER TABLE subagent_steers ADD COLUMN resend_key TEXT NOT NULL DEFAULT '';

-- 文件库的文件不随对话删除，之后别的对话也能用它；登记在那个对话里的打码标记与来源关系要跟着文件留下（T28）。留下的行 thread_id 为
-- NULL、scope 仍是原来的对话：条目 key 只在那个输入框里有意义。所以去掉「NULL 只能是首页」的约束，两张表照原样重建。
-- 0158 只把文件自己的标记转到首页名下：来源关系没了，之后再打的码传不到同源的别的副本。
DROP TRIGGER withheld_library_files_detach;
DROP TRIGGER fork_marks_handover;

CREATE TABLE withheld_attachments_new (
    scope      TEXT    NOT NULL,
    thread_id  TEXT    REFERENCES threads (id) ON DELETE CASCADE,
    ref        TEXT    NOT NULL,
    mark       TEXT    NOT NULL,
    released   INTEGER NOT NULL DEFAULT 0 CHECK (released IN (0, 1)),
    rev        INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    withdrawn  INTEGER NOT NULL DEFAULT 0 CHECK (withdrawn IN (0, 1)),
    legacy     INTEGER NOT NULL DEFAULT 0 CHECK (legacy IN (0, 1)),
    PRIMARY KEY (scope, ref, mark)
);
INSERT INTO withheld_attachments_new (scope, thread_id, ref, mark, released, rev, created_at, updated_at, withdrawn, legacy)
SELECT scope, thread_id, ref, mark, released, rev, created_at, updated_at, withdrawn, legacy FROM withheld_attachments;
DROP TABLE withheld_attachments;
ALTER TABLE withheld_attachments_new RENAME TO withheld_attachments;
CREATE INDEX withheld_attachments_ref ON withheld_attachments (ref, released);
CREATE INDEX withheld_attachments_thread ON withheld_attachments (thread_id);
CREATE INDEX withheld_attachments_rev ON withheld_attachments (rev);

CREATE TABLE attachment_lineage_new (
    scope      TEXT    NOT NULL,
    thread_id  TEXT    REFERENCES threads (id) ON DELETE CASCADE,
    child      TEXT    NOT NULL,
    parent     TEXT    NOT NULL,
    kind       TEXT    NOT NULL CHECK (kind IN ('same', 'plain', 'redacted', 'root')),
    name       TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    uploaded   INTEGER CHECK (uploaded IN (0, 1)),
    PRIMARY KEY (scope, child, parent, kind)
);
INSERT INTO attachment_lineage_new (scope, thread_id, child, parent, kind, name, created_at, uploaded)
SELECT scope, thread_id, child, parent, kind, name, created_at, uploaded FROM attachment_lineage;
DROP TABLE attachment_lineage;
ALTER TABLE attachment_lineage_new RENAME TO attachment_lineage;
CREATE INDEX attachment_lineage_child ON attachment_lineage (child);
CREATE INDEX attachment_lineage_parent ON attachment_lineage (parent);
CREATE INDEX attachment_lineage_thread ON attachment_lineage (thread_id);

-- 同 0160，未改动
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

-- 整个输入框的记录一起留下：文件的来源关系要经过它的条目 key 与别的附件才连得起来。派线程时从文件库复制出去的附件归那个线程，同样还在。
-- 还有 fork 时归 fork（上面那个触发器），等最后一个也删掉再留下。文件都没了之后由定期清理删掉（ListOrphanMarkScopes）。
-- +goose StatementBegin
CREATE TRIGGER library_marks_outlive_thread BEFORE DELETE ON threads
WHEN NOT EXISTS (SELECT 1 FROM threads AS t WHERE t.id <> OLD.id
    AND (t.image_scope = COALESCE(OLD.image_scope, OLD.id) OR t.id = OLD.image_scope))
BEGIN
    UPDATE attachment_lineage SET thread_id = NULL
    WHERE thread_id = OLD.id AND scope IN (
        SELECT l.scope FROM attachment_lineage AS l WHERE l.thread_id = OLD.id
          AND (EXISTS (SELECT 1 FROM assistant_files AS f WHERE f.id IN (l.child, l.parent))
            OR EXISTS (SELECT 1 FROM attachments AS a WHERE a.id IN (l.child, l.parent) AND a.thread_id IS NOT OLD.id))
        UNION SELECT w.scope FROM withheld_attachments AS w WHERE w.thread_id = OLD.id
          AND (EXISTS (SELECT 1 FROM assistant_files AS f WHERE f.id = w.ref)
            OR EXISTS (SELECT 1 FROM attachments AS a WHERE a.id = w.ref AND a.thread_id IS NOT OLD.id)));
    UPDATE withheld_attachments SET thread_id = NULL
    WHERE thread_id = OLD.id AND scope IN (
        SELECT l.scope FROM attachment_lineage AS l WHERE l.thread_id IS NULL
        UNION SELECT w.scope FROM withheld_attachments AS w WHERE w.thread_id = OLD.id
          AND (EXISTS (SELECT 1 FROM assistant_files AS f WHERE f.id = w.ref)
            OR EXISTS (SELECT 1 FROM attachments AS a WHERE a.id = w.ref AND a.thread_id IS NOT OLD.id)));
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER library_marks_outlive_thread;
DROP TRIGGER fork_marks_handover;

CREATE TABLE withheld_attachments_new (
    scope      TEXT    NOT NULL,
    thread_id  TEXT    REFERENCES threads (id) ON DELETE CASCADE,
    ref        TEXT    NOT NULL,
    mark       TEXT    NOT NULL,
    released   INTEGER NOT NULL DEFAULT 0 CHECK (released IN (0, 1)),
    rev        INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    withdrawn  INTEGER NOT NULL DEFAULT 0 CHECK (withdrawn IN (0, 1)),
    legacy     INTEGER NOT NULL DEFAULT 0 CHECK (legacy IN (0, 1)),
    PRIMARY KEY (scope, ref, mark),
    CHECK (thread_id IS NOT NULL OR scope = 'home')
);
INSERT INTO withheld_attachments_new (scope, thread_id, ref, mark, released, rev, created_at, updated_at, withdrawn, legacy)
SELECT scope, thread_id, ref, mark, released, rev, created_at, updated_at, withdrawn, legacy FROM withheld_attachments
WHERE thread_id IS NOT NULL OR scope = 'home';
DROP TABLE withheld_attachments;
ALTER TABLE withheld_attachments_new RENAME TO withheld_attachments;
CREATE INDEX withheld_attachments_ref ON withheld_attachments (ref, released);
CREATE INDEX withheld_attachments_thread ON withheld_attachments (thread_id);
CREATE INDEX withheld_attachments_rev ON withheld_attachments (rev);

CREATE TABLE attachment_lineage_new (
    scope      TEXT    NOT NULL,
    thread_id  TEXT    REFERENCES threads (id) ON DELETE CASCADE,
    child      TEXT    NOT NULL,
    parent     TEXT    NOT NULL,
    kind       TEXT    NOT NULL CHECK (kind IN ('same', 'plain', 'redacted', 'root')),
    name       TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    uploaded   INTEGER CHECK (uploaded IN (0, 1)),
    PRIMARY KEY (scope, child, parent, kind),
    CHECK (thread_id IS NOT NULL OR scope = 'home')
);
INSERT INTO attachment_lineage_new (scope, thread_id, child, parent, kind, name, created_at, uploaded)
SELECT scope, thread_id, child, parent, kind, name, created_at, uploaded FROM attachment_lineage
WHERE thread_id IS NOT NULL OR scope = 'home';
DROP TABLE attachment_lineage;
ALTER TABLE attachment_lineage_new RENAME TO attachment_lineage;
CREATE INDEX attachment_lineage_child ON attachment_lineage (child);
CREATE INDEX attachment_lineage_parent ON attachment_lineage (parent);
CREATE INDEX attachment_lineage_thread ON attachment_lineage (thread_id);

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

-- 同 0158，未改动
-- +goose StatementBegin
CREATE TRIGGER withheld_library_files_detach BEFORE DELETE ON threads
BEGIN
    UPDATE OR IGNORE withheld_attachments SET scope = 'home', thread_id = NULL
    WHERE thread_id = OLD.id AND ref GLOB 'afl_*';
END;
-- +goose StatementEnd

ALTER TABLE subagent_steers DROP COLUMN resend_key;
ALTER TABLE subagent_steers DROP COLUMN image_refs;
ALTER TABLE subagent_steers DROP COLUMN outcome;
