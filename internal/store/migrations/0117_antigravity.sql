-- +goose Up
-- M50：Antigravity 订阅模型供应商的设置与账号状态（单行）。凭据与会话库在 <data_dir>/antigravity 下，不进这张表；
-- 额度只放内存。
CREATE TABLE antigravity_settings (
    id               INTEGER PRIMARY KEY CHECK (id = 1),
    enabled          INTEGER NOT NULL DEFAULT 0 CHECK (enabled IN (0,1)),
    risk_ack_at      INTEGER,                       -- 主人确认条款风险的时刻；NULL = 没确认
    cloak            INTEGER NOT NULL DEFAULT 1 CHECK (cloak IN (0,1)),
    system_placement TEXT    NOT NULL DEFAULT 'user' CHECK (system_placement IN ('user','append')),
    cloak_rules      TEXT    NOT NULL DEFAULT '[]', -- 主人追加的改写规则（JSON 数组，agyapi.CloakRule）
    account_state    TEXT    NOT NULL DEFAULT 'signed_out'
                     CHECK (account_state IN ('signed_out','ok','reauth','verification','suspended')),
    account_email    TEXT,
    account_detail   TEXT,                          -- 验证链接或停用原文
    roster           TEXT    NOT NULL DEFAULT '[]', -- 模型名单（JSON 数组，agyapi.Model）
    roster_at        INTEGER,
    agy_version      TEXT,                          -- 最近一次探到的 agy 版本
    updated_at       INTEGER NOT NULL
);

-- +goose Down
DROP TABLE antigravity_settings;
