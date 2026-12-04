-- +goose Up
-- M42：守门人。Bot 对外部世界的动作（MCP tools/call、对外类 oryn 操作）执行前先过审：全局设置、
-- 已成功发过的收件人（限额里的「新收件人」计数），以及每次受审动作的记录（兼作每个 Bot 的卡片队列）。

-- 全局设置，单行。mode：ask 每个受审动作都出卡、auto 漏斗 + 两阶段审查、allow 主人亲发的回合放行（底线与限额仍生效）。
-- tool_rules：工具级覆盖 JSON [{surface, target, decision}]，decision ∈ allow / ask / deny / floor；
-- untrusted_servers：不信任其工具注解的 MCP 服务器名 JSON 数组；
-- identities / block_instructions：JSON 字符串数组；allow_instructions：JSON [{text, scheduleId?, createdAt, expiresAt?}]；
-- environment：主人写的环境描述。条数与长度上限由应用层校验。
CREATE TABLE gate_settings (
    id                         INTEGER PRIMARY KEY CHECK (id = 1),
    mode                       TEXT    NOT NULL DEFAULT 'auto' CHECK (mode IN ('ask', 'auto', 'allow')),
    tool_rules                 TEXT    NOT NULL DEFAULT '[]',
    untrusted_servers          TEXT    NOT NULL DEFAULT '[]',
    quota_hourly               INTEGER NOT NULL DEFAULT 100 CHECK (quota_hourly > 0),
    quota_new_recipients_daily INTEGER NOT NULL DEFAULT 50 CHECK (quota_new_recipients_daily > 0),
    quota_per_message          INTEGER NOT NULL DEFAULT 50 CHECK (quota_per_message > 0),
    bulk_delete_threshold      INTEGER NOT NULL DEFAULT 10 CHECK (bulk_delete_threshold > 0),
    identities                 TEXT    NOT NULL DEFAULT '[]',
    environment                TEXT    NOT NULL DEFAULT '',
    allow_instructions         TEXT    NOT NULL DEFAULT '[]',
    block_instructions         TEXT    NOT NULL DEFAULT '[]',
    updated_at                 INTEGER NOT NULL
);
INSERT INTO gate_settings (id, updated_at) VALUES (1, CAST(strftime('%s', 'now') AS INTEGER) * 1000);

-- 每个 Bot 成功发过的对外地址（邮件地址、@ 账号、电话，已规范化）；对外消息放行并执行成功后写入，已存在则不动。
CREATE TABLE gate_recipients (
    bot_id        TEXT    NOT NULL REFERENCES bots (id),
    address       TEXT    NOT NULL,
    first_sent_at INTEGER NOT NULL,
    PRIMARY KEY (bot_id, address)
);
CREATE INDEX gate_recipients_first_sent ON gate_recipients (bot_id, first_sent_at);

-- 每次受审动作一行：既是审计明细，也是卡片队列（每个 Bot 至多一行 carded，其余 queued 按 created_at 排队）。
-- thread_id 不设外键：对话删除后记录仍保留。request 是重放所需的原始请求（MCP 为路由键 + JSON-RPC 体，oryn 为 op + args）；
-- verdict 是第二阶段的输出 JSON，未到第二阶段时为 NULL。path 是判定路径，stage 是走到的审查阶段（0 未调模型）；
-- recipients / new_recipients 是本次对外目标数与其中的新地址数（非对外为 0）；authorized_by 是判官引用的可信块条目 JSON；
-- schedule_id 是触发本回合的定时（同一定时至多一张待批卡）；card 是出卡时程序算好的卡面 JSON（排队的卡亮出、重启补亮时据此
-- 重建，不出卡的记录为 '{}'）。
CREATE TABLE gate_reviews (
    id              TEXT    PRIMARY KEY,                 -- grv_<ULID>
    bot_id          TEXT    NOT NULL REFERENCES bots (id),
    thread_id       TEXT    NOT NULL,
    surface         TEXT    NOT NULL CHECK (surface IN ('mcp', 'oryn')),
    target          TEXT    NOT NULL,
    fingerprint     TEXT    NOT NULL,
    request         TEXT    NOT NULL,
    verdict         TEXT,
    path            TEXT    NOT NULL CHECK (path IN ('allow_mode', 'tool_deny', 'floor', 'quota', 'cooldown', 'tool_ask',
                                                     'tool_allow', 'skipped', 'retry_allowed', 'insisted', 'stage1',
                                                     'stage2', 'ask_mode', 'review_failed')),
    stage           INTEGER NOT NULL DEFAULT 0 CHECK (stage IN (0, 1, 2)),
    latency_ms      INTEGER NOT NULL DEFAULT 0,
    model           TEXT    NOT NULL DEFAULT '',
    recipients      INTEGER NOT NULL DEFAULT 0,
    new_recipients  INTEGER NOT NULL DEFAULT 0,
    authorized_by   TEXT    NOT NULL DEFAULT '[]',
    schedule_id     TEXT,
    outcome         TEXT    NOT NULL CHECK (outcome IN ('allowed', 'skipped', 'blocked', 'refused', 'queued', 'carded',
                                                        'approved', 'denied', 'expired', 'failed')),
    reason          TEXT    NOT NULL DEFAULT '',
    card            TEXT    NOT NULL DEFAULT '{}',
    confirmation_id TEXT,                                -- 亮卡后对应的 assistant_confirmations.id
    owner_turn      BOOLEAN NOT NULL,
    created_at      INTEGER NOT NULL,
    decided_at      INTEGER
);
CREATE INDEX gate_reviews_queue ON gate_reviews (bot_id, outcome, created_at);
CREATE INDEX gate_reviews_bot ON gate_reviews (bot_id, created_at);
CREATE INDEX gate_reviews_fingerprint ON gate_reviews (thread_id, fingerprint, created_at);
CREATE INDEX gate_reviews_created ON gate_reviews (created_at);
CREATE UNIQUE INDEX gate_reviews_confirmation ON gate_reviews (confirmation_id) WHERE confirmation_id IS NOT NULL;

-- +goose Down
DROP INDEX gate_reviews_confirmation;
DROP INDEX gate_reviews_created;
DROP INDEX gate_reviews_fingerprint;
DROP INDEX gate_reviews_bot;
DROP INDEX gate_reviews_queue;
DROP TABLE gate_reviews;
DROP INDEX gate_recipients_first_sent;
DROP TABLE gate_recipients;
DROP TABLE gate_settings;
