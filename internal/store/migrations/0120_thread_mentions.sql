-- +goose Up
-- 线程提及：主人在某线程的输入框里用 @ 提及了另一条线程（消息正文里写作 thread://<id>）。
-- 记下「谁提到了谁」，orb 内的 agent 因此可以用 `oryn thread send` 给被提及的线程发消息（仍须满足同项目 / 同 Space 的
-- 读取规则，见 docs/protocol.md「线程提及」）。只记主人亲发的消息；自动化投递（定时、agent 间消息）里的 thread:// 不算。
CREATE TABLE thread_mentions (
    thread_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    target_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (thread_id, target_id)
) WITHOUT ROWID;
CREATE INDEX thread_mentions_target ON thread_mentions (target_id);

-- +goose Down
DROP TABLE thread_mentions;
