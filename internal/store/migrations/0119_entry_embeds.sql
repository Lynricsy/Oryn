-- +goose Up
-- M51 快照（docs/plan-m51.md 契约 2）：助手消息里 `![…](本地媒体路径)` 的目标由 orbd 在复制该行时存成 blob，随 entries.append
-- 的 embeds 上报。一行一个 (条目, 目标)；第一次上报为准（插入 ON CONFLICT DO NOTHING），重发与 reset 重发都不覆盖。
-- target 是 agent 写的目标（CommonMark 目的地的值，见 internal/embedref），Web 按它对号；mime 按扩展名、限白名单。
-- 同一事务另把 sha256 登记进 blob_refs（线程删除前 blob 不被回收）。线程删除时级联删除。
CREATE TABLE entry_embeds (
    thread_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    entry_id   TEXT    NOT NULL,
    target     TEXT    NOT NULL,
    sha256     TEXT    NOT NULL,
    size       INTEGER NOT NULL,
    mime       TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (thread_id, entry_id, target)
) WITHOUT ROWID;
-- blob 接口按 sha 取登记的媒体类型、分享页按 (线程, sha) 授权
CREATE INDEX entry_embeds_sha ON entry_embeds (sha256, thread_id);

-- +goose Down
DROP INDEX entry_embeds_sha;
DROP TABLE entry_embeds;
