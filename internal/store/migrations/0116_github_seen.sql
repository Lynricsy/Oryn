-- +goose Up
-- 线程已知的 GitHub 对象（CI 回流的已知集合）：投递过、或经共享等待 / 显式确认 / 出站代理可证明的读取看到过的对象。
-- key 用对象标识：check_run:<id>、status:<id>（一次检查运行或一条提交状态；重跑是新的一次运行，换 id）。
-- CI 回流只列出不在集合里的失败项；全部已知时不投递。
CREATE TABLE github_seen (
    thread_id TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    repo_id   INTEGER NOT NULL,
    number    INTEGER NOT NULL,
    key       TEXT    NOT NULL,
    head_sha  TEXT    NOT NULL, -- 看到时 PR 的头提交（审计与排查用）
    source    TEXT    NOT NULL CHECK (source IN ('delivered', 'wait', 'ack', 'egress')),
    seen_at   INTEGER NOT NULL,
    PRIMARY KEY (thread_id, repo_id, number, key)
);
CREATE INDEX github_seen_at ON github_seen (seen_at);

-- +goose Down
DROP TABLE github_seen;
