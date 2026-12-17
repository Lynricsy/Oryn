-- +goose Up
-- 输入框草稿的跨设备同步：每线程一份主草稿。rev 只增不减（清空也只是把正文置空、rev + 1），保存须带上基于的 rev，
-- 不一致的过期保存不覆盖主草稿，按设备存成冲突副本（每设备最新一份）。state 是前端 JSON 编码的占位表与附件，服务端不解析。
-- sent_rev / sent_device / cleared_rev：最近一次随消息发出的草稿版本、发出的设备与发送时清空后的 rev
-- （去重同一版本的重复发送；发出设备在没有别的改动时可以基于 sent_rev 继续保存）。
CREATE TABLE thread_composer_drafts (
    thread_id   TEXT    PRIMARY KEY REFERENCES threads(id) ON DELETE CASCADE,
    rev         INTEGER NOT NULL,
    text        TEXT    NOT NULL,
    state       TEXT    NOT NULL,
    device      TEXT    NOT NULL DEFAULT '',
    updated_at  INTEGER NOT NULL,
    sent_rev    INTEGER NOT NULL DEFAULT 0,
    sent_device TEXT    NOT NULL DEFAULT '',
    cleared_rev INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE thread_composer_conflicts (
    thread_id  TEXT    NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    id         TEXT    NOT NULL,
    device     TEXT    NOT NULL,
    text       TEXT    NOT NULL,
    state      TEXT    NOT NULL,
    base_rev   INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (thread_id, id),
    UNIQUE (thread_id, device)
);

-- +goose Down
DROP TABLE thread_composer_conflicts;
DROP TABLE thread_composer_drafts;
