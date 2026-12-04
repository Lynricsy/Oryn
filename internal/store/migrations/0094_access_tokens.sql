-- +goose Up
-- M38：带作用域的访问令牌（oat_…，库里只存哈希）与对外线程 API。见 docs/plan-m38.md 第 1 节。
CREATE TABLE access_tokens (
    id             TEXT    PRIMARY KEY,            -- tok_<ULID>
    name           TEXT    NOT NULL,
    token_hash     TEXT    NOT NULL UNIQUE,        -- ids.Hash(oat_…)
    hint           TEXT    NOT NULL,               -- 明文末 4 位，列表里显示 oat_…abcd
    scopes         TEXT    NOT NULL,               -- 空格分隔、排序去重；Go 侧校验取值
    project_scoped BOOLEAN NOT NULL DEFAULT 0,     -- 1 = 只能用 access_token_projects 里的项目（行被级联删光时一个都不能用）
    created_at     INTEGER NOT NULL,
    expires_at     INTEGER,                        -- 按 D3，非空
    last_used_at   INTEGER,
    last_denied_at INTEGER,                        -- 白名单外请求的审计节流（每令牌每分钟最多一条）
    revoked_at     INTEGER
);
CREATE TABLE access_token_projects (
    token_id   TEXT NOT NULL REFERENCES access_tokens (id) ON DELETE CASCADE,
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    PRIMARY KEY (token_id, project_id)
);
-- 令牌建的线程（D1 的归属依据，也是每小时建线程上限的计数源）；与线程行同一事务写入（CreateParams.InitTx）
CREATE TABLE access_token_threads (
    thread_id  TEXT    PRIMARY KEY REFERENCES threads (id) ON DELETE CASCADE,
    token_id   TEXT    NOT NULL REFERENCES access_tokens (id),
    created_at INTEGER NOT NULL
);
CREATE INDEX access_token_threads_token ON access_token_threads (token_id, created_at);
-- 无外键：行比令牌与线程活得久，保留 90 天。
CREATE TABLE access_token_audit (
    id         INTEGER PRIMARY KEY,
    at         INTEGER NOT NULL,
    token_id   TEXT    NOT NULL,
    token_name TEXT    NOT NULL,                   -- 名称快照
    action     TEXT    NOT NULL CHECK (action IN ('token_created', 'token_revoked', 'create_thread', 'send_message', 'denied')),
    thread_id  TEXT,
    project_id TEXT,
    ip         TEXT    NOT NULL DEFAULT '',
    status     INTEGER NOT NULL,                   -- HTTP 状态
    code       TEXT,                               -- 错误码（成功为 NULL）
    detail     TEXT    NOT NULL DEFAULT '',        -- 摘要：len=<字节> sha256=<前 12 位>、被拒的 METHOD 路径模板等；从不存正文
    ok         BOOLEAN NOT NULL
);
CREATE INDEX access_token_audit_token ON access_token_audit (token_id, id);
CREATE INDEX access_token_audit_at    ON access_token_audit (at);
-- D6：不可信线程（令牌、webhook 及其子线程）；子线程据此继承
ALTER TABLE threads ADD COLUMN untrusted BOOLEAN NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE threads DROP COLUMN untrusted;
DROP TABLE access_token_audit;
DROP TABLE access_token_threads;
DROP TABLE access_token_projects;
DROP TABLE access_tokens;
