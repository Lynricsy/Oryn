-- +goose Up
-- 研究员的思考档位（与 model 同一组设置）：NULL = 与全局助手相同。
ALTER TABLE research_settings ADD COLUMN thinking_level TEXT;

-- +goose Down
ALTER TABLE research_settings DROP COLUMN thinking_level;
