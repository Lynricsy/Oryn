-- +goose Up
-- M42：守门人。Bot 对外部世界的动作（MCP tools/call、对外类 oryn 操作）执行前先过审：全局设置、「始终允许」grant，
-- 以及每次受审动作的记录（兼作每个 Bot 的卡片队列）。

-- 全局设置，单行。mode：ask 每次出卡、auto 审查 + 红线 + grant、allow 主人亲发的回合全部放行；
-- 说明是主人保存的 JSON 字符串数组，作为可信输入交给审查模型。
CREATE TABLE gate_settings (
    id                 INTEGER PRIMARY KEY CHECK (id = 1),
    mode               TEXT    NOT NULL DEFAULT 'auto' CHECK (mode IN ('ask', 'auto', 'allow')),
    allow_instructions TEXT    NOT NULL DEFAULT '[]',
    block_instructions TEXT    NOT NULL DEFAULT '[]',
    updated_at         INTEGER NOT NULL
);
INSERT INTO gate_settings (id, updated_at) VALUES (1, CAST(strftime('%s', 'now') AS INTEGER) * 1000);

-- 「始终允许」：单 Bot、单面、精确指纹，到 expires_at 失效；同一指纹再次选择只刷新 expires_at 与 summary。
CREATE TABLE gate_grants (
    id          TEXT    PRIMARY KEY,                     -- ggr_<ULID>
    bot_id      TEXT    NOT NULL REFERENCES bots (id),
    surface     TEXT    NOT NULL CHECK (surface IN ('mcp', 'oryn')),
    fingerprint TEXT    NOT NULL,                        -- sha256(bot_id | surface | 目标 | 规范化参数)
    target      TEXT    NOT NULL,
    summary     TEXT    NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    expires_at  INTEGER NOT NULL,
    UNIQUE (bot_id, surface, fingerprint)
);

-- 每次受审动作一行：既是审计明细，也是卡片队列（每个 Bot 至多一行 carded，其余 queued 按 created_at 排队）。
-- thread_id 不设外键：对话删除后记录仍保留。request 是重放所需的原始请求（MCP 为路由键 + JSON-RPC 体，oryn 为 op + args）；
-- verdict 是审查模型输出的 JSON，未调用审查时为 NULL。
CREATE TABLE gate_reviews (
    id              TEXT    PRIMARY KEY,                 -- grv_<ULID>
    bot_id          TEXT    NOT NULL REFERENCES bots (id),
    thread_id       TEXT    NOT NULL,
    surface         TEXT    NOT NULL CHECK (surface IN ('mcp', 'oryn')),
    target          TEXT    NOT NULL,
    fingerprint     TEXT    NOT NULL,
    request         TEXT    NOT NULL,
    verdict         TEXT,
    outcome         TEXT    NOT NULL CHECK (outcome IN ('allowed', 'queued', 'carded', 'approved', 'granted', 'denied',
                                                        'expired', 'refused', 'failed')),
    reason          TEXT    NOT NULL DEFAULT '',
    confirmation_id TEXT,                                -- 亮卡后对应的 assistant_confirmations.id
    owner_turn      BOOLEAN NOT NULL,
    created_at      INTEGER NOT NULL,
    decided_at      INTEGER
);
CREATE INDEX gate_reviews_queue ON gate_reviews (bot_id, outcome, created_at);
CREATE INDEX gate_reviews_thread ON gate_reviews (thread_id, created_at);
CREATE INDEX gate_reviews_created ON gate_reviews (created_at);
CREATE UNIQUE INDEX gate_reviews_confirmation ON gate_reviews (confirmation_id) WHERE confirmation_id IS NOT NULL;

-- +goose Down
DROP INDEX gate_reviews_confirmation;
DROP INDEX gate_reviews_created;
DROP INDEX gate_reviews_thread;
DROP INDEX gate_reviews_queue;
DROP TABLE gate_reviews;
DROP TABLE gate_grants;
DROP TABLE gate_settings;
