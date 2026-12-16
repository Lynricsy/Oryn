-- +goose Up
-- Bot 自己提的建议卡（bot_suggestions.kind = 'bot'）每 24 小时新建的上限：NULL = 默认（3），0 = 不许提。
ALTER TABLE bots ADD COLUMN suggest_daily INTEGER CHECK (suggest_daily BETWEEN 0 AND 20);

-- +goose Down
ALTER TABLE bots DROP COLUMN suggest_daily;
