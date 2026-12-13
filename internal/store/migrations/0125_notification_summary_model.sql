-- +goose Up
-- 通知摘要的独立模型与思考档位。
-- owner.notify_summary_model：`provider/id`，NULL = config.yml 的 default 角色（不复用 smol）；
-- owner.notify_summary_thinking_level：思考档位（off / minimal / low / medium / high / xhigh / max），NULL = 不指定（模型缺省）。
ALTER TABLE owner ADD COLUMN notify_summary_model TEXT;
ALTER TABLE owner ADD COLUMN notify_summary_thinking_level TEXT
    CHECK (notify_summary_thinking_level IN ('off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'));

-- +goose Down
ALTER TABLE owner DROP COLUMN notify_summary_thinking_level;
ALTER TABLE owner DROP COLUMN notify_summary_model;
