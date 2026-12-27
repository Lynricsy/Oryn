-- +goose Up
-- 一次模型请求的计费方式（internal/billing）：subscription = 订阅内，metered = 按量付费的 API key。
-- 没有对应的行就是判断不了，也包括这张表之前的全部用量。键与 usage_records.ukey 相同；不并进那张表，
-- 因为用量行会随条目重发与回填删掉重建，而计费方式只在请求发生时知道一次。
CREATE TABLE usage_billing (
    ukey    TEXT PRIMARY KEY,
    ts      INTEGER NOT NULL,
    billing TEXT NOT NULL
) WITHOUT ROWID;
CREATE INDEX usage_billing_ts ON usage_billing (ts);

-- +goose Down
DROP TABLE usage_billing;
