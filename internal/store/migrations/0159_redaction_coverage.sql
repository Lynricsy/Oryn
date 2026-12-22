-- +goose Up
-- 能不能发送按一份内容自己的派生链判断：链上要包含这张图全部还没撤销的打码（规则见 internal/threads/lineage.go）。
-- uploaded：附件的内容由上传它的条目决定，与之后哪些草稿条目引用它无关。1 = 上传时写入的 same 关系，0 = 其余；
-- NULL = 升级前写入、分不清是哪一种。升级前的 same 关系里，每个附件最早的那一条就是上传它的条目；有并列的不猜。
ALTER TABLE attachment_lineage ADD COLUMN uploaded INTEGER CHECK (uploaded IN (0, 1));
UPDATE attachment_lineage AS l SET uploaded = 1
WHERE l.kind = 'same' AND NOT EXISTS (
    SELECT 1 FROM attachment_lineage AS o
    WHERE o.kind = 'same' AND o.parent = l.parent AND o.child <> l.child AND o.created_at <= l.created_at);
-- legacy：升级前的标记，没有记下由哪份副本完成。
ALTER TABLE withheld_attachments ADD COLUMN legacy INTEGER NOT NULL DEFAULT 0 CHECK (legacy IN (0, 1));
UPDATE withheld_attachments SET legacy = 1;

-- +goose Down
ALTER TABLE withheld_attachments DROP COLUMN legacy;
ALTER TABLE attachment_lineage DROP COLUMN uploaded;
