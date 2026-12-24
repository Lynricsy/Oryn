-- +goose Up
-- 打码之后撤回子 agent 还没读到的插话（T28）。key 就是交给 Core 的 orynMessageId：全局唯一，不复用。
-- outcome：空 = 还没问过 Core；removed = 撤回了，还没补发完；resent = 去掉不可发送的图后由 resend_key 那条替代；
-- returned = 原来的会话已经不在，放回了输入框；taken = 已经送达，收不回来；unknown = 无法确认是否送达；unsupported = Core 不支持撤回；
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

-- 删对话时整个输入框的记录都先留下（文件的来源关系要经过它的条目 key、派线程时复制出去的附件才连得起来，中间隔着几个已经删掉的对话也一样）。
-- 还有 fork 时归 fork（上面那个触发器），等最后一个也删掉再留下。同源的文件都没了之后由定期清理删掉（threads.DropOrphanMarks）。
-- +goose StatementBegin
CREATE TRIGGER library_marks_outlive_thread BEFORE DELETE ON threads
WHEN NOT EXISTS (SELECT 1 FROM threads AS t WHERE t.id <> OLD.id
    AND (t.image_scope = COALESCE(OLD.image_scope, OLD.id) OR t.id = OLD.image_scope))
BEGIN
    UPDATE attachment_lineage SET thread_id = NULL WHERE thread_id = OLD.id;
    UPDATE withheld_attachments SET thread_id = NULL WHERE thread_id = OLD.id;
END;
-- +goose StatementEnd

-- 投递到环境磁盘上的附件副本。附件变成不可发送之后要删掉，断线时删不了，留到连上再删（threads/withheld_copies.go）。
CREATE TABLE orb_attachment_copies (
    thread_id    TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    orb_id       TEXT    NOT NULL REFERENCES orbs (id) ON DELETE CASCADE,
    dir          TEXT    NOT NULL, -- 在哪个线程的附件目录里；随环境复制过来的在原来那个线程的
    ref          TEXT    NOT NULL,
    state        INTEGER NOT NULL DEFAULT 0 CHECK (state IN (0, 1, 2)), -- 0 在磁盘上，1 删过、没删掉，2 已经删掉
    delivered_at INTEGER NOT NULL,
    PRIMARY KEY (thread_id, orb_id, dir, ref)
);
-- 协调宿主的文件库目录里不可发送的文件：所有助手与 Space 对话共用一份，同步成功才算删掉
CREATE INDEX orb_attachment_copies_ref ON orb_attachment_copies (ref);
CREATE TABLE host_library_copies (
    orb_id TEXT    NOT NULL REFERENCES orbs (id) ON DELETE CASCADE,
    ref    TEXT    NOT NULL,
    state  INTEGER NOT NULL CHECK (state IN (1, 2)),
    PRIMARY KEY (orb_id, ref)
);
CREATE INDEX orb_attachment_copies_orb ON orb_attachment_copies (orb_id);
-- 升级前投递的没有登记：绑定到线程的附件都当作投递过
INSERT INTO orb_attachment_copies (thread_id, orb_id, dir, ref, delivered_at)
SELECT t.id, t.orb_id, t.id, a.id, a.created_at FROM threads AS t JOIN orbs AS o ON o.id = t.orb_id AND o.state <> 'deleted'
JOIN attachments AS a ON a.thread_id = t.id OR a.id IN (SELECT g.attachment_id FROM attachment_grants AS g WHERE g.thread_id = t.id)
UNION
SELECT t.id, t.orb_id, a.thread_id, a.id, a.created_at FROM threads AS t JOIN orbs AS o ON o.id = t.orb_id AND o.state <> 'deleted'
JOIN attachment_grants AS g ON g.thread_id = t.id JOIN attachments AS a ON a.id = g.attachment_id AND a.thread_id IS NOT NULL;

-- +goose Down
DROP TABLE host_library_copies;
DROP TABLE orb_attachment_copies;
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
