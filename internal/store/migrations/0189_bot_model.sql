-- +goose Up
-- 按 Bot 单独选模型（"provider/id"）：NULL = 跟随通用设置（assistant_settings.model）。这里存的是主人的选择；
-- 主线对话正在用的模型仍在 threads.model。
ALTER TABLE bots ADD COLUMN model TEXT;

-- +goose Down
ALTER TABLE bots DROP COLUMN model;
