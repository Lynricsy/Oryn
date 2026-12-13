-- +goose Up
-- 线程提及不再授予联系权限：orb 内的 `oryn thread send / show / wait` 改为与 `oryn thread pull` 同一范围（亲属、同项目、
-- 同 Space 与本 orb 挂载了其仓库的项目的线程），0120 记下的「谁提到了谁」没有用处了。
DROP TABLE thread_mentions;

-- +goose Down
CREATE TABLE thread_mentions (
    thread_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    target_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (thread_id, target_id)
) WITHOUT ROWID;
CREATE INDEX thread_mentions_target ON thread_mentions (target_id);
