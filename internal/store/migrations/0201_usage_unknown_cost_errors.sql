-- +goose Up
-- 出图失败时未收到用量，但供应商可能已收费。旧记录和明确未收费的失败都保持原样。
ALTER TABLE usage_records ADD COLUMN unknown_cost_error BOOLEAN NOT NULL DEFAULT 0;
-- 15 分钟汇总只需补读这类稀少的失败，不改写已有汇总或它的触发器。
CREATE INDEX usage_unknown_cost_error_ts ON usage_records (unknown_cost_error, ts) WHERE unknown_cost_error = 1;

-- +goose Down
DROP INDEX usage_unknown_cost_error_ts;
ALTER TABLE usage_records DROP COLUMN unknown_cost_error;
