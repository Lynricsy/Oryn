-- +goose Up
-- 通知摘要的独立模型与思考档位。
-- owner.notify_summary_model：`provider/id`，NULL = 按 config.yml 的 smol → default 回落链；
-- owner.notify_summary_thinking：思考档位（off / minimal / low / medium / high / xhigh / max），NULL = 不指定（模型缺省）。
ALTER TABLE owner ADD COLUMN notify_summary_model TEXT;
ALTER TABLE owner ADD COLUMN notify_summary_thinking TEXT
    CHECK (notify_summary_thinking IN ('off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'));

-- +goose Down
ALTER TABLE owner DROP COLUMN notify_summary_thinking;
ALTER TABLE owner DROP COLUMN notify_summary_model;
